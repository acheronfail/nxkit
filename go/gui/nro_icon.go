package gui

import (
	"encoding/binary"
	"fmt"
	"io"
	"os"
)

const (
	nroMagicOffset          = 0x10
	nroSizeOffset           = 0x18
	nroHeaderSize           = 0x80
	nroAssetHeaderSize      = 0x38
	nroAssetHeaderMagic     = "ASET"
	nroIconSectionOffset    = 0x8
	nroAssetSectionSizeSkip = 0x8
)

type nroAssets struct {
	icon, nacp, romfs *io.SectionReader
}

func readNROAssets(input io.ReaderAt, size int64) (nroAssets, error) {
	var header [nroHeaderSize]byte
	if _, err := input.ReadAt(header[:], 0); err != nil {
		return nroAssets{}, fmt.Errorf("couldn’t read the NRO header: %w", err)
	}
	if string(header[nroMagicOffset:nroMagicOffset+4]) != "NRO0" {
		return nroAssets{}, fmt.Errorf("this file is not an NRO")
	}
	assetStart := int64(binary.LittleEndian.Uint32(header[nroSizeOffset:]))
	if assetStart < nroHeaderSize || assetStart > size {
		return nroAssets{}, fmt.Errorf("NRO size is out of bounds")
	}
	if assetStart == size {
		return nroAssets{}, nil
	}
	var assetHeader [nroAssetHeaderSize]byte
	if _, err := input.ReadAt(assetHeader[:], assetStart); err != nil {
		return nroAssets{}, fmt.Errorf("couldn’t read the NRO asset header: %w", err)
	}
	if string(assetHeader[:4]) != nroAssetHeaderMagic || binary.LittleEndian.Uint32(assetHeader[4:]) != 0 {
		return nroAssets{}, fmt.Errorf("invalid or unsupported NRO asset header")
	}
	var assets nroAssets
	available := uint64(size - assetStart)
	type assetRange struct{ start, end uint64 }
	var ranges []assetRange
	for i, asset := range [...]struct {
		name   string
		reader **io.SectionReader
	}{{"icon", &assets.icon}, {"NACP", &assets.nacp}, {"RomFS", &assets.romfs}} {
		field := nroIconSectionOffset + 16*i
		offset := binary.LittleEndian.Uint64(assetHeader[field:])
		length := binary.LittleEndian.Uint64(assetHeader[field+nroAssetSectionSizeSkip:])
		if length == 0 {
			continue
		}
		if offset < nroAssetHeaderSize || offset > available || length > available-offset {
			return nroAssets{}, fmt.Errorf("NRO %s asset is out of bounds", asset.name)
		}
		end := offset + length
		for _, existing := range ranges {
			if offset < existing.end && existing.start < end {
				return nroAssets{}, fmt.Errorf("NRO %s overlaps another asset", asset.name)
			}
		}
		ranges = append(ranges, assetRange{offset, end})
		*asset.reader = io.NewSectionReader(input, assetStart+int64(offset), int64(length))
	}
	return assets, nil
}

func extractNROIcon(path string) (string, func(), error) {
	input, err := os.Open(path)
	if err != nil {
		return "", func() {}, err
	}
	defer input.Close()
	info, err := input.Stat()
	if err != nil {
		return "", func() {}, err
	}
	assets, err := readNROAssets(input, info.Size())
	if err != nil {
		return "", func() {}, err
	}
	if assets.icon == nil {
		return "", func() {}, fmt.Errorf("NRO does not contain an icon")
	}
	output, err := os.CreateTemp("", "nxkit-nro-icon-*.jpg")
	if err != nil {
		return "", func() {}, err
	}
	cleanup := func() { _ = os.Remove(output.Name()) }
	_, copyErr := io.Copy(output, assets.icon)
	closeErr := output.Close()
	if copyErr != nil || closeErr != nil {
		cleanup()
		if copyErr != nil {
			return "", func() {}, copyErr
		}
		return "", func() {}, closeErr
	}
	return output.Name(), cleanup, nil
}
