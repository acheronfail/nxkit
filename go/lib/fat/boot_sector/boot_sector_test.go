package boot_sector_test

import (
	"encoding/binary"
	"fmt"
	"testing"

	"github.com/acheronfail/nxkit/lib/fat/boot_sector"
	"github.com/stretchr/testify/require"
)

func bootSector(clusterCount uint32, fatType boot_sector.FatType) []byte {
	const sector = 512
	b := make([]byte, sector)
	binary.LittleEndian.PutUint16(b[11:], sector)
	b[13], b[16] = 1, 1
	reserved, rootSectors := uint32(1), uint32(1)
	fatSectors := ((clusterCount+2)*uint32(fatType) + (sector*8 - 1)) / (sector * 8)
	if fatType == boot_sector.Fat32 {
		reserved, rootSectors = 32, 0
		binary.LittleEndian.PutUint32(b[36:], fatSectors)
		binary.LittleEndian.PutUint32(b[44:], 2)
	} else {
		binary.LittleEndian.PutUint16(b[17:], sector/32)
		binary.LittleEndian.PutUint16(b[22:], uint16(fatSectors))
	}
	binary.LittleEndian.PutUint16(b[14:], uint16(reserved))
	binary.LittleEndian.PutUint32(b[32:], reserved+fatSectors+rootSectors+clusterCount)
	binary.LittleEndian.PutUint16(b[510:], 0xaa55)
	return b
}

func TestDetermineFATTypeAtClusterCountBoundaries(t *testing.T) {
	for _, test := range []struct {
		clusters uint32
		fatType  boot_sector.FatType
	}{
		{4084, boot_sector.Fat12},
		{4085, boot_sector.Fat16},
		{65524, boot_sector.Fat16},
		{65525, boot_sector.Fat32},
	} {
		t.Run(fmt.Sprint(test.clusters), func(t *testing.T) {
			boot, err := boot_sector.NewBootSector(bootSector(test.clusters, test.fatType))
			require.NoError(t, err)
			require.Equal(t, test.fatType, boot.FatType())
		})
	}
}

func TestMalformedBootSectorsReturnError(t *testing.T) {
	for _, test := range []struct {
		name       string
		change     func([]byte)
		wantErrMsg string
	}{
		{"sector size", func(b []byte) { clear(b[11:13]) }, "invalid FAT volume geometry"},
		{"cluster size", func(b []byte) { b[13] = 0 }, "invalid FAT volume geometry"},
		{"volume too short", func(b []byte) { binary.LittleEndian.PutUint32(b[32:], 1) }, "invalid FAT volume geometry"},
		{"FAT32 signature", func(b []byte) { clear(b[510:]) }, "invalid boot sector signature: 0x0000"},
	} {
		t.Run(test.name, func(t *testing.T) {
			b := bootSector(65526, boot_sector.Fat32)
			test.change(b)
			_, err := boot_sector.NewBootSector(b)
			require.EqualError(t, err, test.wantErrMsg)
		})
	}
}
