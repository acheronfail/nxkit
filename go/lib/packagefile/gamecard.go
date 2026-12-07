package packagefile

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"slices"
)

const (
	mediaUnit         = 0x200
	keyAreaSize       = 0x1000
	usualRootOffset   = 0xf000
	cardHeaderSize    = 0x200
	rootAddressOffset = 0x130
	rootLengthOffset  = 0x138
	rootHashOffset    = 0x140
	hfsRecordSize     = 0x40
	maxHFSDirectory   = 4 << 20
	maxHFSEntries     = 16384
)

var le = binary.LittleEndian

type gamecard struct {
	base, rootOffset, rootSize int64
	rootHash                   [32]byte
	header                     [cardHeaderSize]byte
	partitions                 []partition
}

type partition struct {
	entry   Entry
	entries []Entry
}

func readGamecard(reader io.ReaderAt, size int64, compressed bool) (*gamecard, error) {
	card := &gamecard{}
	if _, err := reader.ReadAt(card.header[:], 0); err != nil || string(card.header[0x100:0x104]) != "HEAD" {
		card.base = keyAreaSize
		if _, err := reader.ReadAt(card.header[:], card.base); err != nil || string(card.header[0x100:0x104]) != "HEAD" {
			return nil, errors.New("missing XCI game-card header")
		}
	}
	declared := le.Uint64(card.header[rootAddressOffset:])
	if declared < mediaUnit || declared > 0x10000 || declared%mediaUnit != 0 {
		return nil, fmt.Errorf("invalid XCI root offset 0x%x", declared)
	}
	card.rootOffset = card.base + int64(declared)
	// Some XCZ writers retain the source HEAD and place the repacked root at 0xf000.
	var magic [4]byte
	if _, err := reader.ReadAt(magic[:], card.rootOffset); err != nil || string(magic[:]) != "HFS0" {
		fallback := card.base + usualRootOffset
		if !compressed || fallback == card.rootOffset {
			return nil, errors.New("missing XCI root HFS0 directory")
		}
		card.rootOffset = fallback
	}
	root, headerSize, err := readHFS(reader, card.rootOffset, size, true, compressed)
	if err != nil {
		return nil, fmt.Errorf("root HFS0: %w", err)
	}
	card.rootSize = headerSize
	copy(card.rootHash[:], card.header[rootHashOffset:rootHashOffset+32])
	var secure bool
	for _, entry := range root {
		switch entry.Name {
		case "secure":
			secure = true
		case "normal", "update", "logo":
		default:
			return nil, fmt.Errorf("unknown game-card partition %q", entry.Name)
		}
		part := partition{entry: entry}
		if entry.StoredSize > 0 {
			part.entries, _, err = readHFS(reader, entry.offset, entry.offset+entry.StoredSize, false, false)
			if err != nil {
				return nil, fmt.Errorf("%s HFS0: %w", entry.Name, err)
			}
			for i := range part.entries {
				part.entries[i].Partition = entry.Name
			}
		} else if entry.Name == "secure" {
			return nil, errors.New("empty secure partition")
		}
		card.partitions = append(card.partitions, part)
	}
	if !secure {
		return nil, errors.New("missing secure partition")
	}
	return card, nil
}

func readHFS(reader io.ReaderAt, offset, end int64, root, compressed bool) ([]Entry, int64, error) {
	var fixed [16]byte
	if offset < 0 || end-offset < int64(len(fixed)) {
		return nil, 0, io.ErrUnexpectedEOF
	}
	if _, err := reader.ReadAt(fixed[:], offset); err != nil {
		return nil, 0, err
	}
	if string(fixed[:4]) != "HFS0" {
		return nil, 0, errors.New("missing HFS0 signature")
	}
	count, stringsSize := int64(le.Uint32(fixed[4:])), int64(le.Uint32(fixed[8:]))
	tableSize := count * hfsRecordSize
	headerSize := int64(len(fixed)) + tableSize + stringsSize
	if count > maxHFSEntries || (root && count > 4) || headerSize > maxHFSDirectory || headerSize > end-offset {
		return nil, 0, errors.New("invalid HFS0 directory size")
	}
	p := make([]byte, headerSize-int64(len(fixed)))
	if _, err := reader.ReadAt(p, offset+int64(len(fixed))); err != nil && len(p) > 0 {
		return nil, 0, err
	}
	table := p[:tableSize]
	names := p[tableSize:]
	data := offset + headerSize
	entries := make([]Entry, 0, count)
	seen := make(map[string]bool, count)
	for i := int64(0); i < count; i++ {
		record := table[i*hfsRecordSize : (i+1)*hfsRecordSize]
		nameOffset := int64(le.Uint32(record[16:]))
		if nameOffset >= stringsSize {
			return nil, 0, errors.New("invalid HFS0 filename offset")
		}
		nameEnd := bytes.IndexByte(names[nameOffset:min(stringsSize, nameOffset+256)], 0)
		if nameEnd < 0 {
			return nil, 0, errors.New("unterminated HFS0 filename")
		}
		name := string(names[nameOffset : nameOffset+int64(nameEnd)])
		if !validName(name) || seen[name] {
			return nil, 0, fmt.Errorf("invalid or duplicate HFS0 entry %q", name)
		}
		seen[name] = true
		relative, length := le.Uint64(record), le.Uint64(record[8:])
		hashSize := uint64(le.Uint32(record[20:]))
		capacity := uint64(end - data)
		if relative > capacity || hashSize > length || hashSize > capacity-relative {
			return nil, 0, fmt.Errorf("HFS0 entry %q is out of bounds", name)
		}
		if length > capacity-relative {
			// A repacked XCZ can omit the final alignment bytes of its last partition.
			if !root || !compressed || hashSize != 0 || length-(capacity-relative) > mediaUnit {
				return nil, 0, fmt.Errorf("HFS0 entry %q extends past its container", name)
			}
			length = capacity - relative
		}
		entry := Entry{Name: name, offset: data + int64(relative), StoredSize: int64(length), ExpandedSize: int64(length), hashSize: int64(hashSize)}
		copy(entry.hash[:], record[32:])
		entries = append(entries, entry)
	}
	ranges := slices.Clone(entries)
	slices.SortFunc(ranges, func(a, b Entry) int {
		switch {
		case a.offset < b.offset:
			return -1
		case a.offset > b.offset:
			return 1
		default:
			return 0
		}
	})
	lastEnd := data
	for _, entry := range ranges {
		if entry.StoredSize == 0 {
			continue
		}
		if entry.offset < lastEnd {
			return nil, 0, errors.New("HFS0 entries overlap")
		}
		lastEnd = entry.offset + entry.StoredSize
	}
	return entries, headerSize, nil
}
