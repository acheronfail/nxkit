package fat32_test

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/acheronfail/nxkit/lib/fat/backend/file"
	"github.com/acheronfail/nxkit/lib/fat/fat32"
	"github.com/stretchr/testify/require"
)

func TestFragmentedRootDirectoryCanGrow(t *testing.T) {
	for _, test := range []struct {
		name                 string
		copies               int
		flags                uint16
		activeFat            int
		firstCopyMissingRoot bool
	}{
		{name: "one FAT", copies: 1},
		{name: "mirrored FATs", copies: 2},
		{name: "mirrored FATs prefer second copy", copies: 2, firstCopyMissingRoot: true},
		{name: "active FAT 0", copies: 2, flags: 0x80},
		{name: "active FAT 1", copies: 2, flags: 0x81, activeFat: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			const sector, reserved, clusterCount = 512, 32, 65526
			const fatSectors = ((clusterCount+2)*4 + sector - 1) / sector
			dataStart := reserved + fatSectors*test.copies
			totalSectors := uint32(dataStart + clusterCount)
			img := filepath.Join(t.TempDir(), "fragmented-root.img")
			disk, err := os.Create(img)
			require.NoError(t, err)
			defer disk.Close()
			require.NoError(t, disk.Truncate(int64(totalSectors)*sector))

			boot := make([]byte, sector)
			binary.LittleEndian.PutUint16(boot[11:], sector)
			boot[13] = 1
			binary.LittleEndian.PutUint16(boot[14:], reserved)
			boot[16], boot[21] = byte(test.copies), 0xf8
			binary.LittleEndian.PutUint32(boot[32:], totalSectors)
			binary.LittleEndian.PutUint32(boot[36:], fatSectors)
			binary.LittleEndian.PutUint16(boot[40:], test.flags)
			binary.LittleEndian.PutUint32(boot[44:], 5)
			binary.LittleEndian.PutUint16(boot[510:], 0xaa55)
			_, err = disk.WriteAt(boot, 0)
			require.NoError(t, err)

			// Cluster 5 points to the non-contiguous cluster 8. The high
			// four bits in each FAT32 entry are reserved.
			table := make([]byte, 9*4)
			binary.LittleEndian.PutUint32(table[0:], 0x0ffffff8)
			binary.LittleEndian.PutUint32(table[4:], 0x0fffffff)
			binary.LittleEndian.PutUint32(table[5*4:], 0xa0000008)
			binary.LittleEndian.PutUint32(table[8*4:], 0xbfffffff)
			for i := range test.copies {
				if test.flags == 0 || i == test.activeFat {
					copyBytes := table
					if i == 0 && test.firstCopyMissingRoot {
						copyBytes = bytes.Clone(table)
						clear(copyBytes[5*4 : 6*4])
					}
					_, err = disk.WriteAt(copyBytes, int64(reserved+i*fatSectors)*sector)
					require.NoError(t, err)
				}
			}

			root := make([]byte, sector)
			for i := range sector / 32 {
				copy(root[i*32:], fmt.Sprintf("OLD%05dBIN", i))
			}
			_, err = disk.WriteAt(root, int64(dataStart+5-2)*sector)
			require.NoError(t, err)
			canary := bytes.Repeat([]byte{0x6d}, sector)
			_, err = disk.WriteAt(canary, int64(dataStart+6-2)*sector)
			require.NoError(t, err)

			storage, err := file.OpenFromPath(img, false)
			require.NoError(t, err)
			fs, err := fat32.Open(storage, 0)
			require.NoError(t, err)
			defer fs.Close()
			entries, err := fs.ReadDir("/")
			require.NoError(t, err)
			require.Len(t, entries, sector/32)
			for i := range sector/32 + 1 {
				f, err := fs.OpenFile(fmt.Sprintf("/NEW%05d.BIN", i), os.O_CREATE|os.O_RDWR)
				require.NoError(t, err)
				require.NoError(t, f.Close())
			}
			require.NoError(t, fs.Close())

			for i := range test.copies {
				var entry [4]byte
				_, err := disk.ReadAt(entry[:], int64(reserved+i*fatSectors)*sector+8*4)
				require.NoError(t, err)
				if test.flags != 0 && i != test.activeFat {
					require.Zero(t, binary.LittleEndian.Uint32(entry[:]))
				} else {
					require.EqualValues(t, 0xb0000002, binary.LittleEndian.Uint32(entry[:]))
				}
			}
			actual := make([]byte, len(canary))
			_, err = disk.ReadAt(actual, int64(dataStart+6-2)*sector)
			require.NoError(t, err)
			require.Equal(t, canary, actual)

			storage, err = file.OpenFromPath(img, true)
			require.NoError(t, err)
			reopened, err := fat32.Open(storage, 0)
			require.NoError(t, err)
			defer reopened.Close()
			entries, err = reopened.ReadDir("/")
			require.NoError(t, err)
			require.Len(t, entries, 2*(sector/32)+1)
			require.Equal(t, "OLD00000.BIN", entries[0].LongName())
			require.Equal(t, "NEW00016.BIN", entries[len(entries)-1].LongName())
		})
	}
}
