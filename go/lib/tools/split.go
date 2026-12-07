package tools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
)

type ProgressFunc func(done, total int64)

// Split splits a file into multiple parts
// If asArchive is true, creates a directory structure, otherwise splits into files
// If inPlace is true, modifies the original file
// If splitSize is 0, it will be set automatically
func Split(filePath string, asArchive, inPlace bool, splitSize int64) (string, error) {
	return SplitWithProgress(filePath, asArchive, inPlace, splitSize, nil)
}

func SplitWithProgress(filePath string, asArchive, inPlace bool, splitSize int64, progress ProgressFunc) (string, error) {
	return SplitWithProgressContext(context.Background(), filePath, asArchive, inPlace, splitSize, progress)
}

// SplitFirstPartPath returns the expected path of part 00.
func SplitFirstPartPath(filePath string, asArchive bool) string {
	return splitPartPath(filePath, asArchive, 0)
}

func splitPartPath(filePath string, asArchive bool, part int64) string {
	index := fmt.Sprintf("%02d", part)
	if !asArchive {
		return filePath + "." + index
	}
	ext := filepath.Ext(filePath)
	dir := strings.TrimSuffix(filePath, ext) + "_split" + ext
	return filepath.Join(dir, index)
}

func SplitWithProgressContext(ctx context.Context, filePath string, asArchive, inPlace bool, splitSize int64, progress ProgressFunc) (string, error) {
	result, err := SplitWithResultContext(ctx, filePath, asArchive, inPlace, splitSize, progress)
	if result.ArchiveBitError != nil {
		log.Printf("warning: could not set archive bit on %s: %v", filepath.Dir(result.FirstPart), result.ArchiveBitError)
	}
	if err != nil {
		return "", err
	}
	return filepath.Dir(result.FirstPart), nil
}

// SplitResult describes the created parts and any issue applying the archive bit.
type SplitResult struct {
	FirstPart       string
	ArchiveBitError error
}

// SplitWithResultContext reports archive-bit errors separately from split failures.
func SplitWithResultContext(ctx context.Context, filePath string, asArchive, inPlace bool, splitSize int64, progress ProgressFunc) (SplitResult, error) {
	if err := ctx.Err(); err != nil {
		return SplitResult{}, err
	}
	if splitSize < 0 {
		return SplitResult{}, fmt.Errorf("split size must be positive")
	}
	if splitSize == 0 {
		splitSize = 0x80000000
		if asArchive {
			splitSize = 0xffff0000
		}
	}
	if inPlace {
		info, err := os.Lstat(filePath)
		if err != nil {
			return SplitResult{}, err
		}
		if !info.Mode().IsRegular() {
			return SplitResult{}, fmt.Errorf("splitting in place requires a regular file")
		}
	}

	file, err := os.Open(filePath)
	if err != nil {
		return SplitResult{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return SplitResult{}, err
	}
	size := info.Size()
	count := max(size-1, 0) / splitSize
	outputDir := filepath.Dir(SplitFirstPartPath(filePath, asArchive))

	if asArchive {
		if err := os.Mkdir(outputDir, 0755); err != nil {
			return SplitResult{}, fmt.Errorf("cannot create split folder: %w", err)
		}
	} else {
		entries, err := os.ReadDir(outputDir)
		if err != nil {
			return SplitResult{}, err
		}
		for _, entry := range entries {
			if _, ok := splitPartIndex(entry.Name(), filepath.Base(filePath)+"."); ok {
				return SplitResult{}, fmt.Errorf("split part already exists: %s", entry.Name())
			}
		}
	}

	var created []string
	completed := false
	defer func() {
		if !inPlace && !completed {
			for _, path := range created {
				_ = os.Remove(path)
			}
		}
		if asArchive && !completed {
			_ = os.Remove(outputDir) // Preserve the directory if it still contains parts.
		}
	}()

	first, totalBytes := int64(0), size
	if inPlace {
		first = 1 // The remainder of the original becomes part 00.
		totalBytes = max(size-splitSize, 0)
	}
	if progress != nil {
		progress(0, totalBytes)
	}

	var copiedBytes int64
	for part := count; part >= first; part-- {
		if err := ctx.Err(); err != nil {
			return SplitResult{}, err
		}
		start := part * splitSize
		if _, err := file.Seek(start, io.SeekStart); err != nil {
			return SplitResult{}, err
		}
		path := splitPartPath(filePath, asArchive, part)
		out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0666)
		if err != nil {
			return SplitResult{}, err
		}
		err = copyNWithProgress(ctx, out, file, min(splitSize, size-start), &copiedBytes, totalBytes, progress)
		closeErr := out.Close()
		if err != nil || closeErr != nil {
			_ = os.Remove(path)
			return SplitResult{}, errors.Join(err, closeErr)
		}
		created = append(created, path)
		if inPlace {
			if err := os.Truncate(filePath, start); err != nil {
				_ = os.Remove(path)
				return SplitResult{}, err
			}
		}
	}

	if inPlace {
		if err := file.Close(); err != nil {
			return SplitResult{}, err
		}
		if err := ctx.Err(); err != nil {
			return SplitResult{}, err
		}
		path := SplitFirstPartPath(filePath, asArchive)
		// Reserve part 00 before renaming over our own placeholder.
		reserved, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0666)
		if err != nil {
			return SplitResult{}, err
		}
		if err := reserved.Close(); err != nil {
			_ = os.Remove(path)
			return SplitResult{}, err
		}
		if err := os.Rename(filePath, path); err != nil {
			_ = os.Remove(path)
			return SplitResult{}, err
		}
	}

	result := SplitResult{FirstPart: SplitFirstPartPath(filePath, asArchive)}
	if asArchive {
		// The Switch needs the FAT archive bit to treat the folder as one file.
		result.ArchiveBitError = setArchiveBit(outputDir)
	}
	completed = true
	if progress != nil {
		progress(totalBytes, totalBytes)
	}
	return result, nil
}

func copyNWithProgress(ctx context.Context, dst io.Writer, src io.Reader, bytesToCopy int64, copiedBytes *int64, totalBytes int64, progress ProgressFunc) error {
	if bytesToCopy == 0 {
		return nil
	}

	buf := make([]byte, 1024*1024)
	remaining := bytesToCopy
	for remaining > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}

		readSize := int64(len(buf))
		if remaining < readSize {
			readSize = remaining
		}

		nr, readErr := src.Read(buf[:readSize])
		if nr > 0 {
			nw, writeErr := dst.Write(buf[:nr])
			if writeErr != nil {
				return writeErr
			}
			if nw != nr {
				return io.ErrShortWrite
			}
			remaining -= int64(nw)
			*copiedBytes += int64(nw)
			if progress != nil {
				progress(*copiedBytes, totalBytes)
			}
		}
		if readErr != nil {
			if readErr == io.EOF && remaining == 0 {
				return nil
			}
			return readErr
		}
	}

	return nil
}
