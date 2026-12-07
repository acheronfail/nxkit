package fat12_test

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/acheronfail/nxkit/lib/fat"
	"github.com/acheronfail/nxkit/lib/fat/backend/file"
	"github.com/acheronfail/nxkit/lib/fat/fat12"
	"github.com/stretchr/testify/require"
)

const (
	sectorSize      = 512
	reservedSectors = 1
	fatCopies       = 2
	rootStartSector = reservedSectors + fatCopies
)

func tinyVolume(t *testing.T, dataClusters int) (string, fat.FileSystem) {
	t.Helper()
	totalSectors := rootStartSector + 1 + dataClusters
	image := make([]byte, totalSectors*sectorSize)
	binary.LittleEndian.PutUint16(image[11:], sectorSize)
	image[13] = 1
	binary.LittleEndian.PutUint16(image[14:], reservedSectors)
	image[16] = fatCopies
	binary.LittleEndian.PutUint16(image[17:], sectorSize/32)
	binary.LittleEndian.PutUint16(image[19:], uint16(totalSectors))
	image[21] = 0xf8
	binary.LittleEndian.PutUint16(image[22:], 1)
	binary.LittleEndian.PutUint16(image[510:], 0xaa55)
	for i := range fatCopies {
		copy(image[(reservedSectors+i)*sectorSize:], []byte{0xf8, 0xff, 0xff})
	}
	path := filepath.Join(t.TempDir(), "small-fat12.img")
	require.NoError(t, os.WriteFile(path, image, 0o600))
	storage, err := file.OpenFromPath(path, false)
	require.NoError(t, err)
	fs, err := fat12.Open(storage, 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = fs.Close() })
	return path, fs
}

func TestFailedGrowthLeavesClustersAvailable(t *testing.T) {
	for _, initialSize := range []int{0, sectorSize} {
		t.Run(fmt.Sprintf("initial size %d", initialSize), func(t *testing.T) {
			path, fs := tinyVolume(t, 3)
			f, err := fs.OpenFile("/FIRST.BIN", os.O_CREATE|os.O_RDWR)
			require.NoError(t, err)
			defer f.Close()
			want := bytes.Repeat([]byte{0x42}, initialSize)
			if initialSize > 0 {
				_, err = f.WriteAt(want, 0)
				require.NoError(t, err)
			}
			before, err := os.ReadFile(path)
			require.NoError(t, err)

			// Three physical clusters and hundreds of padding entries in each FAT.
			n, err := f.WriteAt([]byte{1}, 3*sectorSize)
			require.Error(t, err)
			require.Zero(t, n)
			require.Equal(t, int64(initialSize), f.Size())
			after, err := os.ReadFile(path)
			require.NoError(t, err)
			require.True(t, bytes.Equal(before, after), "failed write changed the image")

			remaining := bytes.Repeat([]byte{0x24}, 3*sectorSize-initialSize)
			other, err := fs.OpenFile("/SECOND.BIN", os.O_CREATE|os.O_RDWR)
			require.NoError(t, err)
			defer other.Close()
			n, err = other.WriteAt(remaining, 0)
			require.NoError(t, err)
			require.Equal(t, len(remaining), n)

			actual := make([]byte, initialSize+1)
			n, err = f.ReadAt(actual, 0)
			require.ErrorIs(t, err, io.EOF)
			require.Equal(t, initialSize, n)
			require.Equal(t, want, actual[:n])
		})
	}
}

func TestWriteAtZeroFillsReusedSpace(t *testing.T) {
	_, fs := tinyVolume(t, 4)
	f, err := fs.OpenFile("/OLD.BIN", os.O_CREATE|os.O_RDWR)
	require.NoError(t, err)
	_, err = f.WriteAt(bytes.Repeat([]byte{0xa5}, 2*sectorSize), 0)
	require.NoError(t, err)
	require.NoError(t, f.Close())
	require.NoError(t, fs.Unlink("/OLD.BIN"))

	f, err = fs.OpenFile("/SPARSE.BIN", os.O_CREATE|os.O_RDWR)
	require.NoError(t, err)
	defer f.Close()
	_, err = f.WriteAt([]byte{1}, 0)
	require.NoError(t, err)
	_, err = f.WriteAt([]byte{2}, sectorSize+9)
	require.NoError(t, err)

	want := make([]byte, sectorSize+10)
	want[0], want[len(want)-1] = 1, 2
	got := make([]byte, len(want))
	n, err := f.ReadAt(got, 0)
	require.NoError(t, err)
	require.Equal(t, len(want), n)
	require.True(t, bytes.Equal(want, got), "write gap contains previous file data")
}

func TestDirectoryGrowthClearsReusedCluster(t *testing.T) {
	_, fs := tinyVolume(t, 4)
	require.NoError(t, fs.Mkdir("/LIVE"))
	require.NoError(t, fs.Mkdir("/STALE"))
	f, err := fs.OpenFile("/STALE/GHOST.BIN", os.O_CREATE|os.O_RDWR)
	require.NoError(t, err)
	require.NoError(t, f.Close())
	require.NoError(t, fs.Unlink("/STALE/GHOST.BIN"))
	require.NoError(t, fs.Rmdir("/STALE"))

	for i := range sectorSize/32 - 1 { // The last file requires a second cluster.
		f, err := fs.OpenFile(fmt.Sprintf("/LIVE/F%07d", i), os.O_CREATE|os.O_RDWR)
		require.NoError(t, err)
		require.NoError(t, f.Close())
	}
	entries, err := fs.ReadDir("/LIVE")
	require.NoError(t, err)
	require.Len(t, entries, sectorSize/32+1)
	require.Equal(t, "F0000014", entries[len(entries)-1].LongName())
}

func TestDirectoryInsertKeepsEntriesAfterEndMarkerHidden(t *testing.T) {
	path, fs := tinyVolume(t, 4)
	disk, err := os.OpenFile(path, os.O_RDWR, 0)
	require.NoError(t, err)
	defer disk.Close()
	var stale [32]byte
	copy(stale[:], "GHOST   BIN")
	_, err = disk.WriteAt(stale[:], rootStartSector*sectorSize+32)
	require.NoError(t, err)

	f, err := fs.OpenFile("/FIRST.BIN", os.O_CREATE|os.O_RDWR)
	require.NoError(t, err)
	require.NoError(t, f.Close())
	entries, err := fs.ReadDir("/")
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.Equal(t, "FIRST.BIN", entries[0].LongName())
	var actual [32]byte
	_, err = disk.ReadAt(actual[:], rootStartSector*sectorSize+32)
	require.NoError(t, err)
	stale[0] = 0 // Only the new end marker needs to change.
	require.Equal(t, stale, actual)
}

func TestReadWithCorruptClusterChain(t *testing.T) {
	for _, test := range []struct {
		name   string
		start  uint16
		next   uint16
		read   int
		errMsg string
	}{
		{"invalid start", 50, 0xfff, 0, "cluster number out of range: 50"},
		{"link into FAT padding", 2, 50, 0, "cluster number out of range: 50"},
		{"cycle", 2, 2, 0, "cluster chain repeats cluster 2"},
		{"short chain", 2, 0xfff, sectorSize, io.ErrUnexpectedEOF.Error()},
	} {
		t.Run(test.name, func(t *testing.T) {
			path, empty := tinyVolume(t, 4)
			require.NoError(t, empty.Close())
			disk, err := os.OpenFile(path, os.O_RDWR, 0)
			require.NoError(t, err)
			defer disk.Close()
			var cluster [2]byte
			binary.LittleEndian.PutUint16(cluster[:], test.next)
			for i := range fatCopies {
				_, err := disk.WriteAt(cluster[:], int64((reservedSectors+i)*sectorSize+3))
				require.NoError(t, err)
			}
			var entry [32]byte
			copy(entry[:], "CORRUPT BIN")
			binary.LittleEndian.PutUint16(entry[26:], test.start)
			binary.LittleEndian.PutUint32(entry[28:], 2*sectorSize)
			_, err = disk.WriteAt(entry[:], rootStartSector*sectorSize)
			require.NoError(t, err)

			storage, err := file.OpenFromPath(path, true)
			require.NoError(t, err)
			fs, err := fat12.Open(storage, 0)
			require.NoError(t, err)
			defer fs.Close()
			f, err := fs.OpenFile("/CORRUPT.BIN", os.O_RDONLY)
			require.NoError(t, err)
			defer f.Close()
			n, err := f.ReadAt(make([]byte, 2*sectorSize), 0)
			require.EqualError(t, err, test.errMsg)
			require.Equal(t, test.read, n)
		})
	}
}
