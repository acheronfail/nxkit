package nand

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
)

const cal0HeaderSize = 0x40

type CAL0Info struct {
	Version       uint32
	Model         uint16
	UpdateCount   uint16
	Size          int64
	BodySize      int64
	BodyHash      [sha256.Size]byte
	BodyHashValid bool
	WLANCountries []string
}

// ReadCAL0 reads the header and checks the body hash of a plaintext PRODINFO partition.
func ReadCAL0(partition *io.SectionReader) (CAL0Info, error) {
	var header [cal0HeaderSize]byte
	if _, err := partition.ReadAt(header[:], 0); err != nil {
		return CAL0Info{}, fmt.Errorf("read CAL0 header: %w", err)
	}
	if string(header[:4]) != "CAL0" {
		return CAL0Info{}, fmt.Errorf("invalid CAL0 magic")
	}
	bodySize := int64(binary.LittleEndian.Uint32(header[0x08:0x0c]))
	if bodySize == 0 || cal0HeaderSize+bodySize > partition.Size() {
		return CAL0Info{}, fmt.Errorf("invalid CAL0 body size %d for a %d-byte partition", bodySize, partition.Size())
	}
	hash := sha256.New()
	body := io.NewSectionReader(partition, cal0HeaderSize, bodySize)
	if _, err := io.CopyN(hash, body, bodySize); err != nil {
		return CAL0Info{}, fmt.Errorf("read CAL0 body: %w", err)
	}
	return CAL0Info{
		Version:       binary.LittleEndian.Uint32(header[0x04:0x08]),
		Model:         binary.LittleEndian.Uint16(header[0x0c:0x0e]),
		UpdateCount:   binary.LittleEndian.Uint16(header[0x0e:0x10]),
		Size:          cal0HeaderSize + bodySize,
		BodySize:      bodySize,
		BodyHash:      [sha256.Size]byte(header[0x20:]),
		BodyHashValid: bytes.Equal(hash.Sum(nil), header[0x20:]),
		WLANCountries: cal0WLANCountries(partition, cal0HeaderSize+bodySize),
	}, nil
}

func cal0WLANCountries(partition io.ReaderAt, size int64) []string {
	const tableStart = 0x88
	var countBytes [4]byte
	if size < tableStart {
		return nil
	}
	if _, err := partition.ReadAt(countBytes[:], 0x80); err != nil {
		return nil
	}
	count := int64(binary.LittleEndian.Uint32(countBytes[:]))
	if count == 0 || count > 0x180/3 || tableStart+3*count > size {
		return nil
	}
	table := make([]byte, count*3)
	if _, err := partition.ReadAt(table, tableStart); err != nil {
		return nil
	}
	var countries []string
	for i := 0; i < len(table); i += 3 {
		a, b := table[i], table[i+1]
		if a >= 'A' && a <= 'Z' && b >= 'A' && b <= 'Z' && table[i+2] == 0 {
			countries = append(countries, string(table[i:i+2]))
		}
	}
	return countries
}
