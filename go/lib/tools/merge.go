package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func Merge(path string, inPlace bool) (string, error) {
	return MergeWithProgress(path, inPlace, nil)
}

func MergeWithProgress(path string, inPlace bool, progress ProgressFunc) (string, error) {
	return MergeWithProgressContext(context.Background(), path, inPlace, progress)
}

// MergeOutputPath returns the expected output for the first part of a split.
func MergeOutputPath(path string) (string, error) {
	name := filepath.Base(path)
	dir := filepath.Dir(path)
	if name == "00" {
		ext := filepath.Ext(dir)
		return filepath.Join(filepath.Dir(dir), strings.TrimSuffix(filepath.Base(dir), ext)+"_merged"+ext), nil
	}
	base, ok := strings.CutSuffix(name, ".00")
	if !ok || base == "" {
		return "", errors.New("choose the first part, named 00 or ending in .00")
	}
	return filepath.Join(dir, base), nil
}

// Split uses two digits for the first 100 parts and more digits thereafter.
func splitPartIndex(name, prefix string) (int, bool) {
	index, ok := strings.CutPrefix(name, prefix)
	if !ok || len(index) < 2 {
		return 0, false
	}
	number, err := strconv.Atoi(index)
	return number, err == nil && number >= 0 && index == fmt.Sprintf("%02d", number)
}

func MergeWithProgressContext(ctx context.Context, path string, inPlace bool, progress ProgressFunc) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	output, err := MergeOutputPath(path)
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(path)
	isArchive := filepath.Base(path) == "00"
	prefix := filepath.Base(output) + "."
	if isArchive {
		prefix = ""
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}

	parts := make(map[int]string)
	var totalBytes int64
	for _, entry := range entries {
		index, ok := splitPartIndex(entry.Name(), prefix)
		if !ok {
			continue
		}
		part := filepath.Join(dir, entry.Name())
		info, err := os.Stat(part)
		if err != nil {
			return "", err
		}
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("split part must be a file: %s", entry.Name())
		}
		parts[index] = part
		totalBytes += info.Size()
	}
	if len(parts) == 0 {
		return "", errors.New("no split parts found")
	}
	for i := 0; i < len(parts); i++ {
		if _, ok := parts[i]; !ok {
			return "", fmt.Errorf("missing split part %s%02d", prefix, i)
		}
	}
	if progress != nil {
		progress(0, totalBytes)
	}

	mergedFile, err := os.OpenFile(output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0666)
	if err != nil {
		return "", err
	}
	completed, removedPart := false, false
	defer func() {
		_ = mergedFile.Close()
		if !completed && !removedPart {
			_ = os.Remove(output)
		}
	}()

	var copiedBytes int64
	for i := 0; i < len(parts); i++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		part := parts[i]
		source, err := os.Open(part)
		if err != nil {
			return "", err
		}
		info, err := source.Stat()
		if err == nil {
			err = copyNWithProgress(ctx, mergedFile, source, info.Size(), &copiedBytes, totalBytes, progress)
		}
		_ = source.Close()
		if err != nil {
			return "", err
		}
		if inPlace {
			if err := os.Remove(part); err != nil {
				return "", err
			}
			removedPart = true
		}
	}
	if err := mergedFile.Close(); err != nil {
		return "", err
	}
	if inPlace && isArchive {
		_ = os.Remove(dir)
	}
	completed = true
	if progress != nil {
		progress(totalBytes, totalBytes)
	}
	return output, nil
}
