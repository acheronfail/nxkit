package nand

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

const (
	BootConfigSize     = 0x400
	Package2Offset     = 0x4000
	package2HeaderSize = 0x200
	package2MaxSize    = 0x800000 - Package2Offset
)

var ErrEmptyPackage2 = errors.New("Package2 header is empty")

type BootConfigInfo struct {
	Empty                    bool
	Version                  uint32
	SignedVersion            uint64
	HasSignature             bool
	DebugEnabled             bool
	Package2PlaintextAllowed bool
	Package2UnsignedAllowed  bool
}

// ReadBootConfig reads the BootConfig structure at the start of a BCPKG2 partition.
func ReadBootConfig(partition io.ReaderAt) (BootConfigInfo, error) {
	var config [BootConfigSize]byte
	if _, err := partition.ReadAt(config[:], 0); err != nil {
		return BootConfigInfo{}, fmt.Errorf("read BootConfig: %w", err)
	}
	return BootConfigInfo{
		Empty:                    config == [BootConfigSize]byte{},
		Version:                  binary.LittleEndian.Uint32(config[:4]),
		SignedVersion:            binary.LittleEndian.Uint64(config[0x300:0x308]),
		HasSignature:             [0x100]byte(config[0x200:0x300]) != [0x100]byte{},
		DebugEnabled:             config[0x10]&2 != 0,
		Package2PlaintextAllowed: config[0x308]&1 != 0,
		Package2UnsignedAllowed:  config[0x308]&2 != 0,
	}, nil
}

// OpenPackage2 bounds the on-disk image using the size encoded in its header counter.
// The encrypted header and sections require separate validation after decryption.
func OpenPackage2(partition *io.SectionReader) (*io.SectionReader, error) {
	if partition.Size() < Package2Offset {
		return nil, fmt.Errorf("partition ends before Package2")
	}
	image := io.NewSectionReader(partition, Package2Offset, partition.Size()-Package2Offset)
	size, err := ReadPackage2Size(image)
	if err != nil {
		return nil, err
	}
	return io.NewSectionReader(image, 0, size), nil
}

// ReadPackage2Size checks the size field in a standalone Package2 image or padded image region.
func ReadPackage2Size(image *io.SectionReader) (int64, error) {
	var header [package2HeaderSize]byte
	if _, err := image.ReadAt(header[:], 0); err != nil {
		return 0, fmt.Errorf("read Package2 header: %w", err)
	}
	if header == [package2HeaderSize]byte{} {
		return 0, ErrEmptyPackage2
	}
	// The counter follows the 0x100-byte signature. Three words encode the image size.
	size := int64(binary.LittleEndian.Uint32(header[0x100:0x104]) ^
		binary.LittleEndian.Uint32(header[0x108:0x10c]) ^
		binary.LittleEndian.Uint32(header[0x10c:0x110]))
	if size < package2HeaderSize || size > package2MaxSize || size > image.Size() {
		return 0, fmt.Errorf("invalid Package2 size %d for a %d-byte image region", size, image.Size())
	}
	return size, nil
}
