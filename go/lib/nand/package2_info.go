package nand

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"strings"
)

type Package2Info struct {
	KeyGeneration uint8
	KeyIndex      int // -1 for plaintext or when no matching key was found.
	HasSignature  bool
	BaseOffset    uint32
	Version       uint8
	BootVersion   uint8
	Sections      []Package2Section
	Modules       []Package2Module
	ModulesError  string
}

type Package2Section struct {
	Index      int
	Size       int64
	LoadOffset uint32
	HashValid  bool
}

type Package2Module struct {
	Name      string
	ProgramID uint64
	Version   uint32
	Size      int64
}

// ReadPackage2Info inspects a bounded Package2 image without changing its stored bytes.
// Public header fields remain available if the encrypted header cannot be opened.
func ReadPackage2Info(image *io.SectionReader, keys [][]byte) (Package2Info, error) {
	var header [package2HeaderSize]byte
	if _, err := image.ReadAt(header[:], 0); err != nil {
		return Package2Info{}, err
	}
	var emptySignature [0x100]byte
	metadata := header[0x100:]
	word := binary.LittleEndian.Uint32(metadata[4:8])
	info := Package2Info{
		KeyIndex:      -1,
		KeyGeneration: uint8(word ^ word>>16 ^ word>>24),
		HasSignature:  !bytes.Equal(header[:0x100], emptySignature[:]),
	}
	var block cipher.Block
	if string(metadata[0x50:0x54]) != "PK21" {
		for i, key := range keys {
			if len(key) != aes.BlockSize {
				continue
			}
			candidate, err := aes.NewCipher(key)
			if err != nil {
				return info, err
			}
			var plain [0x100]byte
			cipher.NewCTR(candidate, metadata[:0x10]).XORKeyStream(plain[:], metadata)
			if string(plain[0x50:0x54]) == "PK21" {
				metadata, block, info.KeyIndex = plain[:], candidate, i
				break
			}
		}
		if block == nil {
			return info, fmt.Errorf("Package2 header could not be decrypted. Check the package2 keys in Settings")
		}
	}
	info.BaseOffset = binary.LittleEndian.Uint32(metadata[0x54:0x58])
	info.Version, info.BootVersion = metadata[0x5c], metadata[0x5d]

	var moduleSections [2][]byte
	offset := int64(package2HeaderSize)
	for index := range 4 {
		size := int64(binary.LittleEndian.Uint32(metadata[0x60+index*4:]))
		if size == 0 {
			continue
		}
		if size > image.Size()-offset || offset+size > package2MaxSize {
			return info, fmt.Errorf("Package2 section %d extends past the image", index)
		}
		data := make([]byte, size)
		if _, err := image.ReadAt(data, offset); err != nil {
			return info, fmt.Errorf("read Package2 section %d: %w", index, err)
		}
		hash := sha256.Sum256(data)
		hashStart := 0x80 + index*sha256.Size
		info.Sections = append(info.Sections, Package2Section{
			Index: index, Size: size,
			LoadOffset: binary.LittleEndian.Uint32(metadata[0x70+index*4:]),
			HashValid:  bytes.Equal(hash[:], metadata[hashStart:hashStart+sha256.Size]),
		})
		if index < len(moduleSections) {
			if block != nil {
				ctrStart := 0x10 + index*aes.BlockSize
				cipher.NewCTR(block, metadata[ctrStart:ctrStart+aes.BlockSize]).XORKeyStream(data, data)
			}
			moduleSections[index] = data
		}
		offset += size
	}
	if offset != image.Size() {
		return info, fmt.Errorf("Package2 section sizes do not match the image size")
	}
	if len(moduleSections[1]) > 0 {
		if modules, ok := readINI1Modules(moduleSections[1]); ok {
			info.Modules = modules
		} else {
			info.ModulesError = "The INI1 section is malformed."
		}
		return info, nil
	}
	// Newer kernels embed INI1. Require an aligned header and a complete sequence of KIPs.
	kernel := moduleSections[0]
	for start := 0; start+4 <= len(kernel); {
		next := bytes.Index(kernel[start:], []byte("INI1"))
		if next < 0 {
			break
		}
		start += next
		if start%4 == 0 {
			if modules, ok := readINI1Modules(kernel[start:]); ok && len(modules) > 0 {
				info.Modules = modules
				return info, nil
			}
		}
		start += 4
	}
	info.ModulesError = "No readable INI1 module list was found in the kernel."
	return info, nil
}

func readINI1Modules(data []byte) ([]Package2Module, bool) {
	const iniHeaderSize = 0x10
	const kipHeaderSize = 0x100
	if len(data) < iniHeaderSize || string(data[:4]) != "INI1" || binary.LittleEndian.Uint32(data[12:16]) != 0 {
		return nil, false
	}
	size := int64(binary.LittleEndian.Uint32(data[4:8]))
	count := binary.LittleEndian.Uint32(data[8:12])
	if count > 0x50 || size < iniHeaderSize+int64(count)*kipHeaderSize || size > int64(len(data)) {
		return nil, false
	}
	data = data[iniHeaderSize:size]
	modules := make([]Package2Module, 0, count)
	for range count {
		if len(data) < kipHeaderSize || string(data[:4]) != "KIP1" {
			return nil, false
		}
		storedSize := int64(kipHeaderSize)
		for _, field := range []int{0x28, 0x38, 0x48} {
			storedSize += int64(binary.LittleEndian.Uint32(data[field:]))
		}
		if storedSize > int64(len(data)) {
			return nil, false
		}
		name := strings.TrimRight(string(data[4:0x10]), "\x00")
		for i := range len(name) {
			if name[i] < 0x20 || name[i] > 0x7e {
				return nil, false
			}
		}
		modules = append(modules, Package2Module{
			Name: name, ProgramID: binary.LittleEndian.Uint64(data[0x10:]),
			Version: binary.LittleEndian.Uint32(data[0x18:]), Size: storedSize,
		})
		data = data[storedSize:]
	}
	return modules, true
}
