package nand

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/binary"
	"io"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReadPackage2Info(t *testing.T) {
	key := bytes.Repeat([]byte{0x42}, 16)
	block, err := aes.NewCipher(key)
	require.NoError(t, err)
	ini := make([]byte, 0x10+0x100+3)
	copy(ini, "INI1")
	binary.LittleEndian.PutUint32(ini[4:], uint32(len(ini)))
	binary.LittleEndian.PutUint32(ini[8:], 1)
	copy(ini[0x10:], "KIP1example")
	binary.LittleEndian.PutUint64(ini[0x20:], 0x0100000000000021)
	binary.LittleEndian.PutUint32(ini[0x28:], 4)
	binary.LittleEndian.PutUint32(ini[0x38:], 3)
	for _, embedded := range []bool{false, true} {
		kernel := make([]byte, 64)
		modules := ini
		if embedded {
			copy(kernel, "INI1unrelated")
			kernel = append(kernel, ini...)
			modules = nil
		}
		imageSize := package2HeaderSize + len(kernel) + len(modules)
		header := make([]byte, package2HeaderSize)
		header[0] = 1 // The fixture has signature bytes whose authenticity is unknown.
		metadata := header[0x100:]
		binary.LittleEndian.PutUint32(metadata, uint32(imageSize))
		metadata[4] = 3
		copy(metadata[0x50:], "PK21")
		binary.LittleEndian.PutUint32(metadata[0x54:], 0x80000000)
		metadata[0x5c], metadata[0x5d] = 0x14, 0x10
		var encrypted []byte
		for index, section := range [][]byte{kernel, modules} {
			binary.LittleEndian.PutUint32(metadata[0x60+index*4:], uint32(len(section)))
			iv := metadata[0x10+index*16 : 0x20+index*16]
			iv[0] = byte(index + 42)
			stored := bytes.Clone(section)
			cipher.NewCTR(block, iv).XORKeyStream(stored, stored)
			hash := sha256.Sum256(stored)
			copy(metadata[0x80+index*32:], hash[:])
			encrypted = append(encrypted, stored...)
		}
		counter := bytes.Clone(metadata[:16])
		cipher.NewCTR(block, counter).XORKeyStream(metadata, metadata)
		copy(metadata, counter)
		image := append(header, encrypted...)
		reader := io.NewSectionReader(bytes.NewReader(image), 0, int64(len(image)))
		locked, err := ReadPackage2Info(reader, nil)
		require.ErrorContains(t, err, "could not be decrypted")
		require.EqualValues(t, 3, locked.KeyGeneration)
		require.Empty(t, locked.Sections)
		info, err := ReadPackage2Info(reader, [][]byte{nil, key})
		require.NoError(t, err)
		require.Equal(t, 1, info.KeyIndex)
		require.True(t, info.HasSignature)
		require.EqualValues(t, 0x14, info.Version)
		require.Equal(t, []Package2Module{{Name: "example", ProgramID: 0x0100000000000021, Version: 4, Size: 0x103}}, info.Modules)
		require.Empty(t, info.ModulesError)
		for _, section := range info.Sections {
			require.True(t, section.HashValid)
		}
		image[len(image)-1] ^= 1
		info, err = ReadPackage2Info(reader, [][]byte{key})
		require.NoError(t, err)
		require.False(t, info.Sections[len(info.Sections)-1].HashValid)
	}
}
