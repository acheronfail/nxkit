package romfs

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const (
	romFsHeaderSize = 0x50
	romFsEmptyEntry = 0xffffffff
	maxMetadataSize = 64 << 20
)

type romFsHeader struct {
	headerSize          uint64
	dirHashTableOffset  uint64
	dirHashTableSize    uint64
	dirMetaTableOffset  uint64
	dirMetaTableSize    uint64
	fileHashTableOffset uint64
	fileHashTableSize   uint64
	fileMetaTableOffset uint64
	fileMetaTableSize   uint64
	dataOffset          uint64
}

func parseHeader(r io.Reader) (*romFsHeader, error) {
	var data [0x50]byte
	if _, err := io.ReadFull(r, data[:]); err != nil {
		return nil, fmt.Errorf("failed to read romFsHeader header: %w", err)
	}

	header := &romFsHeader{
		headerSize:          binary.LittleEndian.Uint64(data[0:0x8]),
		dirHashTableOffset:  binary.LittleEndian.Uint64(data[0x8:0x10]),
		dirHashTableSize:    binary.LittleEndian.Uint64(data[0x10:0x18]),
		dirMetaTableOffset:  binary.LittleEndian.Uint64(data[0x18:0x20]),
		dirMetaTableSize:    binary.LittleEndian.Uint64(data[0x20:0x28]),
		fileHashTableOffset: binary.LittleEndian.Uint64(data[0x28:0x30]),
		fileHashTableSize:   binary.LittleEndian.Uint64(data[0x30:0x38]),
		fileMetaTableOffset: binary.LittleEndian.Uint64(data[0x38:0x40]),
		fileMetaTableSize:   binary.LittleEndian.Uint64(data[0x40:0x48]),
		dataOffset:          binary.LittleEndian.Uint64(data[0x48:0x50]),
	}

	return header, nil
}

type romFsDirEntry struct {
	parent   uint32
	sibling  uint32
	child    uint32
	file     uint32
	hash     uint32
	nameSize uint32
	name     []byte
}

func parseDirEntry(r *bytes.Reader) (*romFsDirEntry, error) {
	var data [0x18]byte
	if _, err := io.ReadFull(r, data[:]); err != nil {
		return nil, fmt.Errorf("failed to read romFsDirEntry header: %w", err)
	}

	dirEntry := &romFsDirEntry{
		parent:   binary.LittleEndian.Uint32(data[0x0:0x4]),
		sibling:  binary.LittleEndian.Uint32(data[0x4:0x8]),
		child:    binary.LittleEndian.Uint32(data[0x8:0xc]),
		file:     binary.LittleEndian.Uint32(data[0xc:0x10]),
		hash:     binary.LittleEndian.Uint32(data[0x10:0x14]),
		nameSize: binary.LittleEndian.Uint32(data[0x14:0x18]),
	}

	if uint64(dirEntry.nameSize) > uint64(r.Len()) {
		return nil, fmt.Errorf("RomFS directory name extends past its metadata table")
	}
	if dirEntry.nameSize > 0 {
		dirEntry.name = make([]byte, dirEntry.nameSize)
		if _, err := io.ReadFull(r, dirEntry.name); err != nil {
			return nil, fmt.Errorf("failed to read dir name: %s", err)
		}
	}

	return dirEntry, nil
}

type romFsFileEntry struct {
	parent   uint32
	sibling  uint32
	offset   uint64
	size     uint64
	hash     uint32
	nameSize uint32
	name     []byte
}

func parseFileEntry(r *bytes.Reader) (*romFsFileEntry, error) {
	var data [0x20]byte
	if _, err := io.ReadFull(r, data[:]); err != nil {
		return nil, fmt.Errorf("failed to read romFsFileEntry header: %w", err)
	}

	fileEntry := &romFsFileEntry{
		parent:   binary.LittleEndian.Uint32(data[0x0:0x4]),
		sibling:  binary.LittleEndian.Uint32(data[0x4:0x8]),
		offset:   binary.LittleEndian.Uint64(data[0x8:0x10]),
		size:     binary.LittleEndian.Uint64(data[0x10:0x18]),
		hash:     binary.LittleEndian.Uint32(data[0x18:0x1c]),
		nameSize: binary.LittleEndian.Uint32(data[0x1c:0x20]),
	}

	if uint64(fileEntry.nameSize) > uint64(r.Len()) {
		return nil, fmt.Errorf("RomFS file name extends past its metadata table")
	}
	if fileEntry.nameSize > 0 {
		fileEntry.name = make([]byte, fileEntry.nameSize)
		if _, err := io.ReadFull(r, fileEntry.name); err != nil {
			return nil, fmt.Errorf("failed to read file name: %w", err)
		}
	}

	return fileEntry, nil
}

func parseHashTable(data []byte) ([]uint32, error) {
	if len(data)%4 != 0 {
		return nil, fmt.Errorf("hash table size is not a multiple of 4")
	}

	count := len(data) / 4
	table := make([]uint32, count)

	err := binary.Read(bytes.NewReader(data), binary.LittleEndian, &table)
	if err != nil {
		return nil, fmt.Errorf("failed to parse hash table: %w", err)
	}

	return table, nil
}

type RomFsReader interface {
	io.Reader
	io.ReaderAt
}

type RomFs struct {
	r              RomFsReader
	size           uint64
	header         romFsHeader
	directories    []byte
	files          []byte
	directoryTable []uint32
	fileTable      []uint32
}

type romFsFile struct {
	Path string
	Size uint64
}
type romFsDir struct {
	Path string
}

type visitor struct {
	visitFile func(romFsFile)
	visitDir  func(romFsDir)
}

func (fs *RomFs) getFileEntry(offset uint32) (*romFsFileEntry, error) {
	if uint64(offset) >= uint64(len(fs.files)) || offset%4 != 0 {
		return nil, fmt.Errorf("invalid RomFS file metadata offset")
	}
	return parseFileEntry(bytes.NewReader(fs.files[offset:]))
}

func (fs *RomFs) getDirEntry(offset uint32) (*romFsDirEntry, error) {
	if uint64(offset) >= uint64(len(fs.directories)) || offset%4 != 0 {
		return nil, fmt.Errorf("invalid RomFS directory metadata offset")
	}
	return parseDirEntry(bytes.NewReader(fs.directories[offset:]))
}

func (fs *RomFs) visitFile(offset uint32, currentPath string, v visitor) error {
	for offset != romFsEmptyEntry {
		file, err := fs.getFileEntry(offset)
		if err != nil {
			return err
		}

		v.visitFile(romFsFile{
			Path: filepath.Join(currentPath, string(file.name)),
			Size: file.size,
		})

		offset = file.sibling
	}

	return nil
}

func (fs *RomFs) visitDir(offset uint32, currentPath string, v visitor) error {
	currentDir, err := fs.getDirEntry(offset)
	if err != nil {
		return fmt.Errorf("failed to read dir at offset %d: %s", offset, err)
	}

	currentPath = filepath.Join(currentPath, string(currentDir.name))
	v.visitDir(romFsDir{Path: currentPath})

	if currentDir.file != romFsEmptyEntry {
		if err := fs.visitFile(currentDir.file, currentPath, v); err != nil {
			return err
		}
	}
	if currentDir.child != romFsEmptyEntry {
		if err := fs.visitDir(currentDir.child, currentPath, v); err != nil {
			return err
		}
	}
	if currentDir.sibling != romFsEmptyEntry {
		if err := fs.visitDir(currentDir.sibling, currentPath, v); err != nil {
			return err
		}
	}

	return nil
}

func (fs *RomFs) ListEntries() (entries []string, err error) {
	err = fs.visitDir(0, "/", visitor{
		visitFile: func(f romFsFile) { entries = append(entries, f.Path) },
		visitDir:  func(d romFsDir) { entries = append(entries, d.Path) },
	})

	return
}

func (fs *RomFs) String() string {
	var sb strings.Builder

	sb.WriteString("ROMFS contents:\n")
	_ = fs.visitDir(0, "/", visitor{
		visitFile: func(f romFsFile) { sb.WriteString(f.Path + "\n") },
		visitDir:  func(d romFsDir) { sb.WriteString(d.Path + "\n") },
	})

	return sb.String()
}

func calcPathHash(parent uint32, name string) uint32 {
	hash := parent ^ 123456789
	for i := range len(name) {
		hash = (hash >> 5) | (hash << 27) // rotate right 5 bits
		hash ^= uint32(name[i])
	}
	return hash
}

func (fs *RomFs) findDir(dir string) (*romFsDirEntry, uint32, error) {
	var parent uint32
	for _, name := range strings.Split(strings.Trim(dir, "/"), "/") {
		if name == "" {
			continue
		}
		offset, err := fs.findChildDir(parent, name)
		if err != nil {
			return nil, 0, err
		}
		parent = offset
	}
	entry, err := fs.getDirEntry(parent)
	return entry, parent, err
}

func (fs *RomFs) findChildDir(parent uint32, name string) (uint32, error) {
	bucket := calcPathHash(parent, name) % uint32(len(fs.directoryTable))
	seen := make(map[uint32]bool)
	for offset := fs.directoryTable[bucket]; offset != romFsEmptyEntry; {
		if seen[offset] {
			return 0, fmt.Errorf("cyclic RomFS directory hash chain")
		}
		seen[offset] = true
		entry, err := fs.getDirEntry(offset)
		if err != nil {
			return 0, err
		}
		if entry.parent == parent && string(entry.name) == name {
			return offset, nil
		}
		offset = entry.hash
	}
	return 0, fmt.Errorf("directory not found: %s", name)
}

func (fs *RomFs) findFile(filename string) (*romFsFileEntry, error) {
	_, parent, err := fs.findDir(path.Dir("/" + strings.TrimPrefix(filename, "/")))
	if err != nil {
		return nil, err
	}
	name := path.Base(filename)
	bucket := calcPathHash(parent, name) % uint32(len(fs.fileTable))
	seen := make(map[uint32]bool)
	for offset := fs.fileTable[bucket]; offset != romFsEmptyEntry; {
		if seen[offset] {
			return nil, fmt.Errorf("cyclic RomFS file hash chain")
		}
		seen[offset] = true
		entry, err := fs.getFileEntry(offset)
		if err != nil {
			return nil, err
		}
		if entry.parent == parent && string(entry.name) == name {
			return entry, nil
		}
		offset = entry.hash
	}
	return nil, fmt.Errorf("file not found: %s", filename)
}

// Entry describes a direct child of a RomFS directory.
type Entry struct {
	Name  string
	IsDir bool
	Size  uint64
}

// ReadDir lists one directory without reading any file data.
func (fs *RomFs) ReadDir(dir string) ([]Entry, error) {
	directory, parent, err := fs.findDir(dir)
	if err != nil {
		return nil, err
	}
	var children []Entry
	seen := make(map[string]bool)
	add := func(entry Entry) error {
		name := entry.Name
		if name == "" || name == "." || name == ".." || !utf8.ValidString(name) || strings.ContainsAny(name, "/\\\x00") || seen[name] {
			return fmt.Errorf("invalid or repeated RomFS directory entry %q", name)
		}
		seen[name] = true
		children = append(children, entry)
		return nil
	}
	for offset := directory.child; offset != romFsEmptyEntry; {
		entry, err := fs.getDirEntry(offset)
		if err != nil {
			return nil, err
		}
		if entry.parent != parent {
			return nil, fmt.Errorf("invalid RomFS directory parent")
		}
		if err := add(Entry{Name: string(entry.name), IsDir: true}); err != nil {
			return nil, err
		}
		offset = entry.sibling
	}
	for offset := directory.file; offset != romFsEmptyEntry; {
		entry, err := fs.getFileEntry(offset)
		if err != nil {
			return nil, err
		}
		if entry.parent != parent || !fs.validFileData(entry) {
			return nil, fmt.Errorf("invalid RomFS file entry %q", entry.name)
		}
		if err := add(Entry{Name: string(entry.name), Size: entry.size}); err != nil {
			return nil, err
		}
		offset = entry.sibling
	}
	return children, nil
}

func (fs *RomFs) validFileData(file *romFsFileEntry) bool {
	available := fs.size - fs.header.dataOffset
	return file.offset <= available && file.size <= available-file.offset
}

type Stat struct {
	path string
	size uint64
}

func (s *Stat) Path() string { return s.path }
func (s *Stat) Size() uint64 { return s.size }

func (fs *RomFs) StatFile(path string) (*Stat, error) {
	if _, _, err := fs.findDir(path); err == nil {
		return &Stat{path: path, size: 0}, nil
	}

	if fileEntry, err := fs.findFile(path); err == nil {
		return &Stat{path: path, size: fileEntry.size}, nil
	}

	return nil, fmt.Errorf("no such file or directory: %s", path)
}

func (fs *RomFs) OpenFile(path string) (*io.SectionReader, error) {
	fileEntry, err := fs.findFile(path)
	if err != nil {
		return nil, err
	}
	if !fs.validFileData(fileEntry) {
		return nil, fmt.Errorf("RomFS file data is out of bounds")
	}

	dataStart := int64(fs.header.dataOffset + fileEntry.offset)
	return io.NewSectionReader(fs.r, dataStart, int64(fileEntry.size)), nil
}

func NewRomFs(r RomFsReader) (*RomFs, error) {
	header, err := parseHeader(r)
	if err != nil {
		return nil, err
	}
	size := uint64(math.MaxInt64)
	if sized, ok := r.(interface{ Size() int64 }); ok {
		if sized.Size() < romFsHeaderSize {
			return nil, fmt.Errorf("truncated RomFS")
		}
		size = uint64(sized.Size())
	}
	if header.headerSize != romFsHeaderSize || header.dataOffset < romFsHeaderSize || header.dataOffset > size {
		return nil, fmt.Errorf("invalid RomFS header")
	}
	if header.dirMetaTableSize < 0x18 || header.dirHashTableSize == 0 || header.fileHashTableSize == 0 {
		return nil, fmt.Errorf("missing RomFS metadata tables")
	}
	budget := uint64(maxMetadataSize)
	for _, table := range [...]struct{ offset, length uint64 }{
		{header.dirMetaTableOffset, header.dirMetaTableSize},
		{header.fileMetaTableOffset, header.fileMetaTableSize},
		{header.dirHashTableOffset, header.dirHashTableSize},
		{header.fileHashTableOffset, header.fileHashTableSize},
	} {
		if table.offset < romFsHeaderSize || table.offset > size || table.length > size-table.offset {
			return nil, fmt.Errorf("RomFS metadata table is out of bounds")
		}
		if table.length > budget {
			return nil, fmt.Errorf("RomFS metadata is too large to browse")
		}
		budget -= table.length
	}

	directories := make([]byte, header.dirMetaTableSize)
	if _, err := r.ReadAt(directories[:], int64(header.dirMetaTableOffset)); err != nil {
		return nil, fmt.Errorf("failed to read RomFs directories section: %w", err)
	}

	files := make([]byte, header.fileMetaTableSize)
	if _, err := r.ReadAt(files[:], int64(header.fileMetaTableOffset)); err != nil {
		return nil, fmt.Errorf("failed to read RomFs files section: %w", err)
	}

	directoryTable := make([]byte, header.dirHashTableSize)
	if _, err := r.ReadAt(directoryTable[:], int64(header.dirHashTableOffset)); err != nil {
		return nil, fmt.Errorf("failed to read RomFs directory table: %w", err)
	}
	hashDirectoryTable, err := parseHashTable(directoryTable)
	if err != nil {
		return nil, err
	}

	fileTable := make([]byte, header.fileHashTableSize)
	if _, err := r.ReadAt(fileTable[:], int64(header.fileHashTableOffset)); err != nil {
		return nil, fmt.Errorf("failed to read RomFs directory table: %w", err)
	}
	hashFileTable, err := parseHashTable(fileTable)
	if err != nil {
		return nil, err
	}

	return &RomFs{
		r:              r,
		size:           size,
		header:         *header,
		directories:    directories,
		files:          files,
		directoryTable: hashDirectoryTable,
		fileTable:      hashFileTable,
	}, nil
}
