package nand

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/acheronfail/nxkit/lib/fat/backend"
	"github.com/acheronfail/nxkit/lib/fat/backend/file"
	"github.com/diskfs/go-diskfs/partition/gpt"
)

func NewDumpBackend(path string, readOnly bool) (backend.Storage, error) {
	name := filepath.Base(path)
	if name == "00" || strings.HasSuffix(name, ".00") {
		dirPath := filepath.Dir(path)
		prefix := strings.TrimSuffix(name, "00")
		entries, err := os.ReadDir(dirPath)
		if err != nil {
			return nil, fmt.Errorf("failed to read directory %s: %w", dirPath, err)
		}

		parts := make(map[int]string)
		for _, entry := range entries {
			suffix, ok := strings.CutPrefix(entry.Name(), prefix)
			// File-based emuMMC uses bare, two-digit names alongside BOOT0 and BOOT1.
			if !ok || entry.IsDir() || (prefix == "" && len(suffix) != 2) {
				continue
			}
			index, err := strconv.Atoi(suffix)
			if err == nil && index >= 0 && suffix == fmt.Sprintf("%02d", index) {
				parts[index] = filepath.Join(dirPath, entry.Name())
			}
		}

		if len(parts) > 0 {
			paths := make([]string, len(parts))
			for index := range paths {
				filename, ok := parts[index]
				if !ok {
					return nil, fmt.Errorf("missing dump part %s%02d", prefix, index)
				}
				paths[index] = filename
			}
			return NewSplitDumpBackend(paths, readOnly)
		}
	}

	return NewCombinedDumpBackend(path, readOnly)
}

// OpenRawPartition exposes the GPT entry as a partition-relative reader.
func OpenRawPartition(dump backend.Storage, part *gpt.Partition) (*io.SectionReader, error) {
	stat, err := dump.Stat()
	if err != nil {
		return nil, err
	}
	if stat.Size() <= 0 || part.Start > part.End || part.End >= uint64(stat.Size())/SectorSize {
		return nil, fmt.Errorf("partition bounds are outside the dump")
	}
	start := int64(part.Start * SectorSize)
	size := int64((part.End - part.Start + 1) * SectorSize)
	return io.NewSectionReader(dump, start, size), nil
}

// CombinedBackend represents backend storage for a combined NAND dump (e.g., rawnand.bin)
type CombinedBackend struct {
	backend.Storage
}

func NewCombinedDumpBackend(path string, readOnly bool) (backend.Storage, error) {
	storage, err := file.OpenFromPath(path, readOnly)
	if err != nil {
		return nil, err
	}

	return storage, nil
}

// SplitBackend represents backend storage for split NAND dumps (e.g., rawnand.bin.00, rawnand.bin.01, etc.)
type SplitBackend struct {
	files        []splitFile
	readOnly     bool
	seekLocation int64
	totalSize    int64
	fileMode     os.FileMode
	openFlags    int
	openMode     int
	writable     bool
}

type splitFile struct {
	path   string
	offset int64
	size   int64
	file   *os.File
}

// NewSplitDumpBackend creates a new backend from multiple split dump files
func NewSplitDumpBackend(paths []string, readOnly bool) (backend.Storage, error) {
	if len(paths) == 0 {
		return nil, fmt.Errorf("NewSplitDumpBackend requires at least 1 file path")
	}

	if len(paths) == 1 {
		return NewCombinedDumpBackend(paths[0], readOnly)
	}

	backend := &SplitBackend{
		readOnly:     readOnly,
		fileMode:     0644,
		openMode:     0,
		seekLocation: 0,
		files:        make([]splitFile, len(paths)),
	}

	if readOnly {
		backend.openFlags = os.O_RDONLY
	} else {
		backend.openFlags = os.O_RDWR
		backend.writable = true
	}

	offset := int64(0)
	for i, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			backend.Close()
			return nil, err
		}

		file, err := os.OpenFile(path, backend.openFlags, backend.fileMode)
		if err != nil {
			backend.Close()
			return nil, err
		}

		size := info.Size()
		backend.files[i] = splitFile{
			path:   path,
			offset: offset,
			size:   size,
			file:   file,
		}

		offset += size
	}

	backend.totalSize = offset
	return backend, nil
}

// findFile finds the file containing the given offset
func (sb *SplitBackend) findFile(offset int64) (*splitFile, int64, error) {
	for i := range sb.files {
		file := &sb.files[i]
		if offset >= file.offset && offset < file.offset+file.size {
			return file, offset - file.offset, nil
		}
	}

	return nil, 0, fmt.Errorf("offset %d is out of bounds (total size: %d)", offset, sb.totalSize)
}

// Size returns the size of the virtual device
func (sb *SplitBackend) Size() int64 {
	return sb.totalSize
}

func (sb *SplitBackend) Read(p []byte) (int, error) {
	n, err := sb.ReadAt(p, sb.seekLocation)
	sb.seekLocation += int64(n)
	return n, err
}

func (sb *SplitBackend) Stat() (fs.FileInfo, error) {
	return &NandStats{
		name: sb.files[0].file.Name(),
		size: sb.totalSize,
	}, nil
}

func (sb *SplitBackend) Sys() (*os.File, error) {
	return nil, fmt.Errorf("sys not implemented for SplitBackend")
}

func (sb *SplitBackend) Writable() (backend.WritableFile, error) {
	if sb.readOnly {
		return nil, backend.ErrIncorrectOpenMode
	}
	return sb, nil
}

// IsDumpFile checks whether a file is the open dump or one of its split parts.
func IsDumpFile(dump backend.Storage, file fs.FileInfo) (bool, error) {
	if split, ok := dump.(*SplitBackend); ok {
		for _, part := range split.files {
			info, err := part.file.Stat()
			if err != nil {
				return false, err
			}
			if os.SameFile(info, file) {
				return true, nil
			}
		}
		return false, nil
	}
	info, err := dump.Stat()
	return err == nil && os.SameFile(info, file), err
}

func (sb *SplitBackend) ReadAt(p []byte, offset int64) (int, error) {
	if offset >= sb.totalSize {
		return 0, io.EOF
	}

	totalRead := 0
	toRead := len(p)

	for totalRead < toRead {
		file, localOffset, err := sb.findFile(offset + int64(totalRead))
		if err != nil {
			// EOF or other error
			break
		}

		bytesLeftInFile := file.size - localOffset
		bytesToRead := int64(toRead - totalRead)
		if bytesToRead > bytesLeftInFile {
			bytesToRead = bytesLeftInFile
		}

		n, err := file.file.ReadAt(p[totalRead:totalRead+int(bytesToRead)], localOffset)
		totalRead += n

		if err != nil && err != io.EOF {
			return totalRead, err
		}

		if n < int(bytesToRead) || err == io.EOF {
			break
		}
	}

	if totalRead < toRead {
		return totalRead, io.EOF
	}
	return totalRead, nil
}

func (sb *SplitBackend) WriteAt(p []byte, offset int64) (int, error) {
	if sb.readOnly {
		return 0, fmt.Errorf("cannot write to read-only device")
	}

	if offset >= sb.totalSize {
		return 0, fmt.Errorf("offset %d is out of bounds (total size: %d)", offset, sb.totalSize)
	}

	totalWritten := 0
	toWrite := len(p)

	for totalWritten < toWrite {
		file, localOffset, err := sb.findFile(offset + int64(totalWritten))
		if err != nil {
			break
		}

		bytesLeftInFile := file.size - localOffset
		bytesToWrite := int64(toWrite - totalWritten)
		if bytesToWrite > bytesLeftInFile {
			bytesToWrite = bytesLeftInFile
		}

		n, err := file.file.WriteAt(p[totalWritten:totalWritten+int(bytesToWrite)], localOffset)
		totalWritten += n

		if err != nil {
			return totalWritten, err
		}

		if n < int(bytesToWrite) {
			break
		}
	}

	return totalWritten, nil
}

// Seek is not implemented and will return an error
func (sb *SplitBackend) Seek(offset int64, whence int) (int64, error) {
	return 0, fmt.Errorf("seek not implemented for SplitBackend")
}

// Close closes all the files
func (sb *SplitBackend) Close() error {
	var lastErr error
	for i := range sb.files {
		if sb.files[i].file != nil {
			if err := sb.files[i].file.Close(); err != nil {
				lastErr = err
			}
			sb.files[i].file = nil
		}
	}
	return lastErr
}

// Flush syncs all files to disk
func (sb *SplitBackend) Flush() error {
	if sb.readOnly {
		return nil
	}

	var lastErr error
	for i := range sb.files {
		if sb.files[i].file != nil {
			if err := sb.files[i].file.Sync(); err != nil {
				lastErr = err
			}
		}
	}
	return lastErr
}

// Type returns the type of this implementation
func (sb *SplitBackend) Type() string {
	return "split"
}
