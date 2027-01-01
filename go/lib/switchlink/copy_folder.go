package switchlink

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
)

const maxFolderTransfer = 1 << 50

type folderEntry struct {
	offset int64
	header []byte
	path   string
	info   fs.FileInfo
}

type folderSource struct {
	root    *os.Root
	entries []folderEntry
	size    int64

	mu   sync.Mutex
	file *os.File
	path string
}

// CopyFolder sends a directory tree under its original name. Archive makes the
// Switch expose the top-level folder as one file made of its numbered parts.
func (s *Session) CopyFolder(path, folder string, archive bool) error {
	return s.CopyFolderAs(path, folder, filepath.Base(path), archive)
}

func (s *Session) CopyFolderAs(path, folder, name string, archive bool) error {
	destination := sdCopyDestination(folder, name)
	if filepath.Base(name) != name || !validSDPath(destination) {
		return errors.New("enter an SD folder with a valid path and choose a folder with a valid name")
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return err
	}
	source, err := openFolderSource(root, destination, archive)
	if err != nil {
		root.Close()
		return err
	}
	return s.queue(&Package{Name: name, size: source.size, folder: source}, "copy-folder", destination)
}

// The stream starts with an archive-bit flag byte, followed by records with a
// little-endian 16-bit path length and 64-bit size, then the path and file bytes.
// Directories use an all-ones size. A zero path length ends the stream.
func openFolderSource(root *os.Root, destination string, archive bool) (*folderSource, error) {
	source := &folderSource{root: root}
	flags := byte(0)
	if archive {
		flags = 1
	}
	source.append(folderEntry{header: []byte{flags}}, 0)
	err := fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || path == "." {
			return err
		}
		if !validSDPath(destination + "/" + path) {
			return fmt.Errorf("%q is not a valid path on the Switch SD card", path)
		}
		record := folderEntry{path: path}
		size := ^uint64(0)
		if !entry.IsDir() {
			info, err := entry.Info()
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() {
				return fmt.Errorf("%q is not a regular file or folder", path)
			}
			record.info = info
			size = uint64(info.Size())
		}
		record.header = binary.LittleEndian.AppendUint16(nil, uint16(len(path)))
		record.header = binary.LittleEndian.AppendUint64(record.header, size)
		record.header = append(record.header, path...)
		payload := int64(0)
		if record.info != nil {
			payload = record.info.Size()
		}
		if payload > maxFolderTransfer-source.size-int64(len(record.header))-2 {
			return errors.New("folder is too large to transfer")
		}
		source.append(record, payload)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if archive && !numberedFolder(source.entries[1:]) {
		return nil, errors.New("a split folder must contain only consecutive numbered files starting at 00")
	}
	source.append(folderEntry{header: []byte{0, 0}}, 0)
	return source, nil
}

func numberedFolder(entries []folderEntry) bool {
	if len(entries) == 0 {
		return false
	}
	for _, entry := range entries {
		index, err := strconv.Atoi(entry.path)
		if entry.info == nil || err != nil || index < 0 || index >= len(entries) || entry.path != fmt.Sprintf("%02d", index) {
			return false
		}
	}
	return true
}

func (s *folderSource) append(entry folderEntry, size int64) {
	entry.offset = s.size
	s.entries = append(s.entries, entry)
	s.size += int64(len(entry.header)) + size
}

func (s *folderSource) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.file != nil {
		s.file.Close()
		s.file = nil
	}
	s.root.Close()
}

func (s *folderSource) ReadAt(data []byte, offset int64) (int, error) {
	if offset >= s.size {
		return 0, io.EOF
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	index := sort.Search(len(s.entries), func(i int) bool { return s.entries[i].offset > offset }) - 1
	read := 0
	for _, entry := range s.entries[index:] {
		if len(data) == 0 {
			break
		}
		start := offset - entry.offset
		headerSize := int64(len(entry.header))
		if start < headerSize {
			count := copy(data, entry.header[start:])
			data = data[count:]
			read += count
			offset += int64(count)
			start += int64(count)
		}
		if len(data) > 0 && entry.info != nil && start-headerSize < entry.info.Size() {
			start -= headerSize
			count := min(int64(len(data)), entry.info.Size()-start)
			n, err := s.readFile(entry, data[:count], start)
			read += n
			if err != nil {
				return read, err
			}
			data = data[n:]
			offset += int64(n)
		}
	}
	if len(data) != 0 {
		return read, io.EOF
	}
	return read, nil
}

func (s *folderSource) readFile(entry folderEntry, data []byte, offset int64) (int, error) {
	changed := func() error { return fmt.Errorf("%q changed while the folder was open", entry.path) }
	if s.file == nil || s.path != entry.path {
		if s.file != nil {
			s.file.Close()
			s.file = nil
		}
		info, err := s.root.Lstat(entry.path)
		if err != nil || !os.SameFile(entry.info, info) || !info.Mode().IsRegular() {
			return 0, changed()
		}
		s.file, err = s.root.Open(entry.path)
		if err != nil {
			return 0, err
		}
		s.path = entry.path
	}
	info, err := s.file.Stat()
	if err != nil || !os.SameFile(entry.info, info) || info.Size() != entry.info.Size() || !info.ModTime().Equal(entry.info.ModTime()) {
		return 0, changed()
	}
	return s.file.ReadAt(data, offset)
}
