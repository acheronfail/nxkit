package fat32_test

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/acheronfail/nxkit/lib/fat/backend/file"
	"github.com/acheronfail/nxkit/lib/fat/fat32"
	"github.com/stretchr/testify/require"
)

func TestDirectoryAndFileBeyond4GiB(t *testing.T) {
	const (
		bytesPerSector    = 512
		sectorsPerCluster = 32
		bytesPerCluster   = bytesPerSector * sectorsPerCluster
		reservedSectors   = 32
		fatCopies         = 2
		partitionOffset   = 4096
		boundaryCluster   = 2 + (1<<32)/bytesPerCluster
		clusterCount      = boundaryCluster + 4
		fatSectors        = ((clusterCount+2)*4 + bytesPerSector - 1) / bytesPerSector
		dataSector        = reservedSectors + fatCopies*fatSectors
		totalSectors      = dataSector + clusterCount*sectorsPerCluster
	)

	// Define a FAT32 volume on a sparse file and reserve the low clusters so
	// the first directory and file allocations land beyond 4 GiB.
	path := filepath.Join(t.TempDir(), "large-offset.img")
	image, err := os.Create(path)
	require.NoError(t, err)
	defer image.Close()
	require.NoError(t, image.Truncate(partitionOffset+totalSectors*bytesPerSector))

	var boot [bytesPerSector]byte
	binary.LittleEndian.PutUint16(boot[11:], bytesPerSector)
	boot[13] = sectorsPerCluster
	binary.LittleEndian.PutUint16(boot[14:], reservedSectors)
	boot[16] = fatCopies
	boot[21] = 0xf8
	binary.LittleEndian.PutUint32(boot[32:], totalSectors)
	binary.LittleEndian.PutUint32(boot[36:], fatSectors)
	binary.LittleEndian.PutUint32(boot[44:], 2)
	binary.LittleEndian.PutUint16(boot[510:], 0xaa55)
	_, err = image.WriteAt(boot[:], partitionOffset)
	require.NoError(t, err)

	table := make([]byte, fatSectors*bytesPerSector)
	for i := 0; i < boundaryCluster; i++ {
		binary.LittleEndian.PutUint32(table[i*4:], 0x0ffffff8)
	}
	for i := range fatCopies {
		_, err = image.WriteAt(table, int64(partitionOffset+(reservedSectors+i*fatSectors)*bytesPerSector))
		require.NoError(t, err)
	}

	storage, err := file.OpenFromPath(path, false)
	require.NoError(t, err)
	fs, err := fat32.Open(storage, partitionOffset)
	require.NoError(t, err)
	defer fs.Close()

	require.NoError(t, fs.Mkdir("/BIGDIR"))
	entry := make([]byte, 11)
	directoryOffset := int64(partitionOffset+dataSector*bytesPerSector) + 1<<32
	_, err = image.ReadAt(entry, directoryOffset)
	require.NoError(t, err)
	require.Equal(t, ".          ", string(entry))

	f, err := fs.OpenFile("/BIGDIR/TEST.BIN", os.O_CREATE|os.O_RDWR)
	require.NoError(t, err)
	defer f.Close()
	want := []byte("data above the 4 GiB boundary")
	wrappedOffset := directoryOffset + bytesPerCluster - 1<<32
	canary := make([]byte, len(want))
	for i := range canary {
		canary[i] = 0xa5
	}
	_, err = image.WriteAt(canary, wrappedOffset)
	require.NoError(t, err)

	n, err := f.WriteAt(want, 0)
	require.NoError(t, err)
	require.Equal(t, len(want), n)

	actual := make([]byte, len(want))
	_, err = image.ReadAt(actual, directoryOffset+bytesPerCluster)
	require.NoError(t, err)
	require.Equal(t, want, actual)
	_, err = image.ReadAt(actual, wrappedOffset)
	require.NoError(t, err)
	require.Equal(t, canary, actual)
	require.NoError(t, f.Close())
	require.NoError(t, fs.Close())

	storage, err = file.OpenFromPath(path, true)
	require.NoError(t, err)
	reopened, err := fat32.Open(storage, partitionOffset)
	require.NoError(t, err)
	defer reopened.Close()
	f, err = reopened.OpenFile("/BIGDIR/TEST.BIN", os.O_RDONLY)
	require.NoError(t, err)
	defer f.Close()
	n, err = f.ReadAt(actual, 0)
	require.NoError(t, err)
	require.Equal(t, len(want), n)
	require.Equal(t, want, actual)
}
