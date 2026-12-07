package fat_test

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/acheronfail/nxkit/lib/fat"
	fatbackend "github.com/acheronfail/nxkit/lib/fat/backend"
	"github.com/acheronfail/nxkit/lib/fat/backend/file"
	"github.com/acheronfail/nxkit/lib/fat/fat12"
	"github.com/acheronfail/nxkit/lib/fat/fat16"
	"github.com/acheronfail/nxkit/lib/fat/fat32"
	"github.com/acheronfail/nxkit/lib/fat/testdata"
	"github.com/acheronfail/nxkit/lib/utils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func openFixture(t *testing.T, path string, readOnly bool) fat.FileSystem {
	t.Helper()
	backend, err := file.OpenFromPath(path, readOnly)
	require.NoError(t, err)
	return getFatFsAtOffset(t, backend, 0)
}

func GetFatDiskFs(t *testing.T) fat.FileSystem {
	t.Helper()
	return openFixture(t, testdata.CopyFatDiskImage(t), false)
}

func getFatFsAtOffset(t *testing.T, backend fatbackend.Storage, offset int64) fat.FileSystem {
	t.Helper()

	var fs fat.FileSystem
	var err error
	switch testdata.TestFatType {
	case 12:
		fs, err = fat12.Open(backend, offset)
	case 16:
		fs, err = fat16.Open(backend, offset)
	case 32:
		fs, err = fat32.Open(backend, offset)
	}
	require.NoError(t, err)
	require.NotNil(t, fs)

	return fs
}

func TestWriteWithBackendOffset(t *testing.T) {
	diskBytes, err := os.ReadFile(testdata.GetFatDiskImagePath())
	assert.Nil(t, err)

	const offset = int64(4096)
	prefix := make([]byte, offset)
	for i := range prefix {
		prefix[i] = 0xaa
	}

	diskPath := filepath.Join(t.TempDir(), "offset-disk.img")
	err = os.WriteFile(diskPath, append(prefix, diskBytes...), 0o644)
	assert.Nil(t, err)

	backend, err := file.OpenFromPath(diskPath, false)
	assert.Nil(t, err)
	fs := getFatFsAtOffset(t, backend, offset)

	writtenFile, err := fs.OpenFile("/write/offset-write.txt", os.O_CREATE|os.O_RDWR)
	assert.Nil(t, err)
	n, err := writtenFile.WriteAt([]byte("offset data"), 0)
	assert.Nil(t, err)
	assert.Equal(t, len("offset data"), n)
	err = writtenFile.Close()
	assert.Nil(t, err)
	err = fs.Mkdir("/write/offset-dir")
	assert.Nil(t, err)
	err = fs.Close()
	assert.Nil(t, err)

	updatedBytes, err := os.ReadFile(diskPath)
	assert.Nil(t, err)
	assert.Equal(t, prefix, updatedBytes[:offset])

	backend, err = file.OpenFromPath(diskPath, false)
	assert.Nil(t, err)
	fs = getFatFsAtOffset(t, backend, offset)
	defer fs.Close()

	readFile, err := fs.OpenFile("/write/offset-write.txt", os.O_RDONLY)
	assert.Nil(t, err)
	data := make([]byte, len("offset data"))
	n, err = readFile.ReadAt(data, 0)
	assert.Nil(t, err)
	assert.Equal(t, len(data), n)
	assert.Equal(t, "offset data", string(data))

	entries, err := fs.ReadDir("/write")
	assert.Nil(t, err)
	assert.True(t, slices.ContainsFunc(entries, func(entry fat.DirectoryEntry) bool {
		return entry.LongName() == "offset-dir" && entry.IsDir()
	}))
}

func TestDirectoryKeepsEntriesAfterSecondExpansion(t *testing.T) {
	diskPath := testdata.CopyFatDiskImage(t)
	fs := openFixture(t, diskPath, false)
	t.Cleanup(func() { _ = fs.Close() })

	const directory = "/write/EXPAND"
	const entrySize = 32
	require.NoError(t, fs.Mkdir(directory))
	entriesPerCluster := int(fs.Info()["bytesPerCluster"].(int64)) / entrySize
	// Leave one slot at the end of the second cluster so the long name
	// crosses into the third cluster.
	want := []string{".", ".."}
	for i := range 2*entriesPerCluster - len(want) - 1 {
		name := fmt.Sprintf("F%07d.TXT", i)
		created, err := fs.OpenFile(directory+"/"+name, os.O_CREATE|os.O_RDWR)
		require.NoError(t, err)
		if i == entriesPerCluster-2 {
			_, err = created.WriteAt([]byte("second cluster"), 0)
			require.NoError(t, err)
		}
		require.NoError(t, created.Close())
		want = append(want, name)
	}
	const longName = "crossing the cluster boundary.txt"
	created, err := fs.OpenFile(directory+"/"+longName, os.O_CREATE|os.O_RDWR)
	require.NoError(t, err)
	require.NoError(t, created.Close())
	want = append(want, longName)
	require.NoError(t, fs.Close())

	reopened := openFixture(t, diskPath, true)
	defer reopened.Close()
	entries, err := reopened.ReadDir(directory)
	require.NoError(t, err)
	require.Equal(t, want, utils.MapSlice(entries, func(entry fat.DirectoryEntry) string { return entry.LongName() }))
	requireFileContents(t, reopened, directory+"/"+want[entriesPerCluster], []byte("second cluster"))
}

func TestReadDir(t *testing.T) {
	fs := GetFatDiskFs(t)
	defer fs.Close()

	t.Run("path:/", func(t *testing.T) {
		entries, err := fs.ReadDir("/")
		assert.Nil(t, err)
		assert.Len(t, entries, 8)
		shortNames := utils.MapSlice(entries, func(entry fat.DirectoryEntry) string { return entry.ShortName() })
		assert.Equal(t, []string{"dir", "empty.bin", "INFO.TXT", "AFILEW~1.DAT", "ANOTHE~1", "lower83", "mkdir", "write"}, shortNames)
		longNames := utils.MapSlice(entries, func(entry fat.DirectoryEntry) string { return entry.LongName() })
		assert.Equal(t, []string{"dir", "empty.bin", "INFO.TXT", "a file with a long name.dat", "another file", "lower83", "mkdir", "write"}, longNames)

		assert.True(t, entries[0].IsDir())
		assert.True(t, !entries[1].IsDir())
		assert.True(t, !entries[2].IsDir())
		assert.True(t, !entries[3].IsDir())
		assert.True(t, !entries[4].IsDir())
		assert.True(t, entries[5].IsDir())
		assert.True(t, entries[6].IsDir())
		assert.True(t, entries[7].IsDir())
	})

	t.Run("path:/dir", func(t *testing.T) {
		entries, err := fs.ReadDir("/dir")
		assert.Nil(t, err)
		assert.Len(t, entries, 79)
	})

	t.Run("path:/dir/subdir", func(t *testing.T) {
		entries, err := fs.ReadDir("/dir/subdir")
		assert.Nil(t, err)
		assert.Len(t, entries, 3)
		shortNames := utils.MapSlice(entries, func(entry fat.DirectoryEntry) string { return entry.ShortName() })
		assert.Equal(t, []string{".", "..", "SOME_L~1"}, shortNames)
		longNames := utils.MapSlice(entries, func(entry fat.DirectoryEntry) string { return entry.LongName() })
		assert.Equal(t, []string{".", "..", "some_long_embedded_nameא"}, longNames)
	})

	t.Run("path:/lower83", func(t *testing.T) {
		entries, err := fs.ReadDir("/lower83")
		assert.Nil(t, err)
		assert.Len(t, entries, 6)
		shortNames := utils.MapSlice(entries, func(entry fat.DirectoryEntry) string { return entry.ShortName() })
		assert.Equal(t, []string{".", "..", "lower.low", "lower.UPP", "UPPER.low", "UPPER.UPP"}, shortNames)
	})

	t.Run("path:/not_here", func(t *testing.T) {
		_, err := fs.ReadDir("/not_here")
		assert.EqualError(t, err, "no such file or directory /not_here")
	})

	t.Run("path:/dir/not_here", func(t *testing.T) {
		_, err := fs.ReadDir("/dir/not_here")
		assert.EqualError(t, err, "no such file or directory /dir/not_here")
	})
}

func TestMkdir(t *testing.T) {
	path := testdata.CopyFatDiskImage(t)
	fs := openFixture(t, path, false)
	defer fs.Close()

	testSingleMkdirWorked := func(fs fat.FileSystem) {
		t.Helper()
		entries, err := fs.ReadDir("/mkdir/single")
		assert.Nil(t, err)
		assert.Len(t, entries, 3)
		shortNames := utils.MapSlice(entries, func(entry fat.DirectoryEntry) string { return entry.ShortName() })
		assert.Equal(t, []string{".", "..", "new"}, shortNames)
		longNames := utils.MapSlice(entries, func(entry fat.DirectoryEntry) string { return entry.LongName() })
		assert.Equal(t, []string{".", "..", "new"}, longNames)

		assert.True(t, entries[2].IsDir())
		assert.Equal(t, "new", entries[2].ShortName())
	}

	t.Run("mkdir /mkdir/single/new", func(t *testing.T) {
		err := fs.Mkdir("/mkdir/single/new")
		assert.Nil(t, err)

		testSingleMkdirWorked(fs)

		newFs := openFixture(t, path, true)
		defer newFs.Close()
		testSingleMkdirWorked(newFs)
	})

	t.Run("mkdir requiring new cluster", func(t *testing.T) {
		info := fs.Info()
		bytesPerCluster := info["bytesPerCluster"].(int64)

		// keep adding directories until we go over the cluster size
		i := int64(0)
		for ; i*32 < bytesPerCluster+32; i++ {
			err := fs.Mkdir(fmt.Sprintf("/mkdir/many/%d", i))
			assert.Nil(t, err)
		}

		entries, err := fs.ReadDir("/mkdir/many")
		assert.Nil(t, err)
		entryNames := utils.MapSlice(entries, func(entry fat.DirectoryEntry) string { return entry.ShortName() })
		assert.Len(t, entryNames, int(i+2)) // +2 for . and ..
	})

	t.Run("mkdir with 1 lfn", func(t *testing.T) {
		err := fs.Mkdir("/mkdir/long1/aBcDe")
		assert.Nil(t, err)

		entries, err := fs.ReadDir("/mkdir/long1")
		assert.Nil(t, err)
		shortNames := utils.MapSlice(entries, func(entry fat.DirectoryEntry) string { return entry.ShortName() })
		assert.Equal(t, []string{".", "..", "ABCDE"}, shortNames)
		longNames := utils.MapSlice(entries, func(entry fat.DirectoryEntry) string { return entry.LongName() })
		assert.Equal(t, []string{".", "..", "aBcDe"}, longNames)
	})

	t.Run("mkdir with multiple lfns", func(t *testing.T) {
		err := fs.Mkdir("/mkdir/long2/a_directory_with_a_long_name")
		assert.Nil(t, err)

		entries, err := fs.ReadDir("/mkdir/long2")
		assert.Nil(t, err)
		shortNames := utils.MapSlice(entries, func(entry fat.DirectoryEntry) string { return entry.ShortName() })
		assert.Equal(t, []string{".", "..", "A_DIRE~1"}, shortNames)
		longNames := utils.MapSlice(entries, func(entry fat.DirectoryEntry) string { return entry.LongName() })
		assert.Equal(t, []string{".", "..", "a_directory_with_a_long_name"}, longNames)
	})

	t.Run("mkdir same as volume id", func(t *testing.T) {
		p := fmt.Sprintf("/%s", testdata.GetFatDiskVolumeId())

		err := fs.Mkdir(p)
		assert.Nil(t, err)

		entries, err := fs.ReadDir("/")
		assert.Nil(t, err)
		assert.Len(t, entries, 9)
		shortNames := utils.MapSlice(entries, func(entry fat.DirectoryEntry) string { return entry.ShortName() })
		assert.True(t, slices.Contains(shortNames, fmt.Sprintf("FAT%d-~1", testdata.TestFatType)))
		longNames := utils.MapSlice(entries, func(entry fat.DirectoryEntry) string { return entry.LongName() })
		assert.True(t, slices.Contains(longNames, testdata.GetFatDiskVolumeId()))

		err = fs.Rmdir(p)
		assert.Nil(t, err)
	})
}

func TestOpenFile(t *testing.T) {
	fs := GetFatDiskFs(t)
	defer fs.Close()

	t.Run("read - sfn", func(t *testing.T) {
		file, err := fs.OpenFile("/INFO.TXT", os.O_RDONLY)
		assert.Nil(t, err)

		data := make([]byte, file.Size())
		n, err := file.ReadAt(data, 0)
		assert.Nil(t, err)
		assert.Equal(t, file.Size(), int64(n))
		assert.Equal(t, "text file\n", string(data))
	})

	t.Run("read - open dir", func(t *testing.T) {
		file, err := fs.OpenFile("/mkdir", os.O_RDONLY)
		assert.Nil(t, file)
		assert.EqualError(t, err, "failed to open '/mkdir': is a directory")
	})

	t.Run("read - no file", func(t *testing.T) {
		file, err := fs.OpenFile("/not_here", os.O_RDONLY)
		assert.Nil(t, file)
		assert.EqualError(t, err, "no such file or directory /not_here")
	})

	t.Run("read - lfn", func(t *testing.T) {
		file, err := fs.OpenFile("/a file with a long name.dat", os.O_RDONLY)
		assert.Nil(t, err)

		data := make([]byte, file.Size())
		n, err := file.ReadAt(data, 0)
		assert.Nil(t, err)
		assert.Equal(t, file.Size(), int64(n))
		assert.Equal(t, int64(7168), file.Size())
		assert.Equal(t, make([]byte, 7168), data)
	})

	t.Run("read - lfn by sfn", func(t *testing.T) {
		file, err := fs.OpenFile("/AFILEW~1.DAT", os.O_RDONLY)
		assert.Nil(t, err)

		data := make([]byte, file.Size())
		n, err := file.ReadAt(data, 0)
		assert.Nil(t, err)
		assert.Equal(t, file.Size(), int64(n))
		assert.Equal(t, int64(7168), file.Size())
		assert.Equal(t, make([]byte, 7168), data)
	})

	t.Run("read - less than file size", func(t *testing.T) {
		file, err := fs.OpenFile("/INFO.TXT", os.O_RDONLY)
		assert.Nil(t, err)

		data := make([]byte, 4)
		n, err := file.ReadAt(data, 0)
		assert.Nil(t, err)
		assert.Equal(t, 4, n)
		assert.Equal(t, "text", string(data))
	})

	t.Run("read - more than file size", func(t *testing.T) {
		file, err := fs.OpenFile("/INFO.TXT", os.O_RDONLY)
		assert.Nil(t, err)

		data := make([]byte, 100)
		n, err := file.ReadAt(data, 0)
		assert.Equal(t, io.EOF, err)
		assert.Equal(t, 10, n)
		assert.Equal(t, "text file\n", string(data[:10]))
		assert.Equal(t, make([]byte, 90), data[10:])
	})

	t.Run("read - after close", func(t *testing.T) {
		file, err := fs.OpenFile("/INFO.TXT", os.O_RDONLY)
		assert.Nil(t, err)

		err = file.Close()
		assert.Nil(t, err)

		data := make([]byte, 100)
		_, err = file.ReadAt(data, 0)
		assert.EqualError(t, err, "file already closed")
	})

	t.Run("read - empty file", func(t *testing.T) {
		file, err := fs.OpenFile("/empty.bin", os.O_RDONLY)
		assert.Nil(t, err)

		data := make([]byte, 10)
		n, err := file.ReadAt(data, 0)
		assert.Equal(t, 0, n)
		assert.Equal(t, io.EOF, err)
	})

	t.Run("read - at offset", func(t *testing.T) {
		file, err := fs.OpenFile("/INFO.TXT", os.O_RDONLY)
		assert.Nil(t, err)
		data := make([]byte, 5)
		n, err := file.ReadAt(data, 4)
		assert.Nil(t, err)
		assert.Equal(t, 5, n)
		assert.Equal(t, " file", string(data))
	})

	t.Run("open - create if not exist", func(t *testing.T) {
		file, err := fs.OpenFile("/write/created.txt", os.O_WRONLY|os.O_CREATE)
		assert.Nil(t, err)

		data := make([]byte, 10)
		_, err = file.ReadAt(data, 0)
		assert.EqualError(t, err, "permission denied")

		file, err = fs.OpenFile("/write/created.txt", os.O_RDWR|os.O_CREATE)
		assert.Nil(t, err)
		n, err := file.ReadAt(data, 0)
		assert.Equal(t, io.EOF, err)
		assert.Equal(t, 0, n)

		entries, err := fs.ReadDir("/write")
		assert.Nil(t, err)
		shortNames := utils.MapSlice(entries, func(entry fat.DirectoryEntry) string { return entry.ShortName() })
		assert.True(t, slices.Contains(shortNames, "created.txt"))
	})

	t.Run("open - try volume id", func(t *testing.T) {
		p := fmt.Sprintf("/%s", testdata.GetFatDiskVolumeId())

		// try opening it
		_, err := fs.OpenFile(p, os.O_RDONLY)
		assert.EqualError(t, err, fmt.Sprintf("no such file or directory /%s", testdata.GetFatDiskVolumeId()))

		// create a file with the same name
		_, err = fs.OpenFile(p, os.O_WRONLY|os.O_CREATE)
		assert.Nil(t, err)

		// check vol id is good
		id, err := fs.GetVolumeId()
		assert.Nil(t, err)
		assert.Equal(t, testdata.GetFatDiskVolumeId(), id)

		// now remove for other tests
		err = fs.Unlink(p)
		assert.Nil(t, err)

		// check vol id is still good
		id, err = fs.GetVolumeId()
		assert.Nil(t, err)
		assert.Equal(t, testdata.GetFatDiskVolumeId(), id)
	})

	t.Run("write - not exist", func(t *testing.T) {
		_, err := fs.OpenFile("/write/not_here", os.O_RDONLY)
		assert.EqualError(t, err, "no such file or directory /write/not_here")
	})

	t.Run("write - create if not exist", func(t *testing.T) {
		file, err := fs.OpenFile("/write/new.txt", os.O_RDWR|os.O_CREATE)
		assert.Nil(t, err)

		n, err := file.WriteAt([]byte{0, 1, 2, 3, 4}, 0)
		assert.Nil(t, err)
		assert.Equal(t, 5, n)
		assert.Equal(t, int64(5), file.Size())

		data := make([]byte, 5)
		n, err = file.ReadAt(data, 0)
		assert.Nil(t, err)
		assert.Equal(t, 5, n)
		assert.Equal(t, []byte{0, 1, 2, 3, 4}, data)
	})

	t.Run("write - extend cluster chain", func(t *testing.T) {
		info := fs.Info()
		bytesPerCluster := info["bytesPerCluster"].(int64)

		file, err := fs.OpenFile("/write/extend_cluster.txt", os.O_RDWR|os.O_CREATE|os.O_TRUNC)
		assert.Nil(t, err)

		toWrite := make([]byte, bytesPerCluster)
		for i := range bytesPerCluster {
			toWrite[i] = byte(i)
		}

		n, err := file.WriteAt(toWrite, 0)
		assert.Nil(t, err)
		assert.Equal(t, int(bytesPerCluster), n)
		assert.Equal(t, file.Size(), bytesPerCluster)

		n, err = file.WriteAt([]byte{42}, bytesPerCluster)
		assert.Nil(t, err)
		assert.Equal(t, 1, n)
		assert.Equal(t, file.Size(), bytesPerCluster+1)
	})

	t.Run("write - truncate", func(t *testing.T) {
		// create the file and write some data
		file, err := fs.OpenFile("/write/trunc.txt", os.O_RDWR|os.O_CREATE)
		assert.Nil(t, err)
		n, err := file.WriteAt([]byte{0, 1, 2, 3, 4}, 0)
		assert.Nil(t, err)
		assert.Equal(t, 5, n)
		assert.Equal(t, int64(5), file.Size())
		err = file.Close()
		assert.Nil(t, err)

		// now re-open the file with truncate
		file, err = fs.OpenFile("/write/trunc.txt", os.O_RDWR|os.O_TRUNC)
		assert.Nil(t, err)
		assert.Equal(t, int64(0), file.Size())

		// double check reading the file returns EOF
		data := make([]byte, 5)
		n, err = file.ReadAt(data, 0)
		assert.Equal(t, io.EOF, err)
		assert.Equal(t, 0, n)
	})

}

func TestStat(t *testing.T) {
	fs := GetFatDiskFs(t)
	defer fs.Close()

	t.Run("stat - file", func(t *testing.T) {
		stat, err := fs.Stat("/INFO.TXT")
		assert.Nil(t, err)
		assert.Equal(t, int64(10), stat.Size())
		assert.True(t, !stat.IsReadOnly())
		assert.True(t, !stat.IsHidden())
		assert.True(t, !stat.IsSystem())
		assert.True(t, !stat.IsDir())
		assert.True(t, stat.IsFile())
	})

	t.Run("stat - dir", func(t *testing.T) {
		stat, err := fs.Stat("/dir")
		assert.Nil(t, err)
		assert.Equal(t, int64(0), stat.Size())
		assert.True(t, !stat.IsReadOnly())
		assert.True(t, !stat.IsHidden())
		assert.True(t, !stat.IsSystem())
		assert.True(t, stat.IsDir())
		assert.True(t, !stat.IsFile())
	})
}

func TestUnlink(t *testing.T) {
	fs := GetFatDiskFs(t)
	defer fs.Close()

	t.Run("unlink - empty file", func(t *testing.T) {
		// create empty file
		_, err := fs.OpenFile("/write/unlink", os.O_WRONLY|os.O_CREATE)
		assert.Nil(t, err)

		// check it exists in parent dir
		entries, err := fs.ReadDir("/write")
		assert.Nil(t, err)
		shortNames := utils.MapSlice(entries, func(entry fat.DirectoryEntry) string { return entry.ShortName() })
		assert.True(t, slices.Contains(shortNames, "unlink"))

		// unlink
		err = fs.Unlink("/write/unlink")
		assert.Nil(t, err)

		// check it doesn't exist in parent dir
		entries, err = fs.ReadDir("/write")
		assert.Nil(t, err)
		shortNames = utils.MapSlice(entries, func(entry fat.DirectoryEntry) string { return entry.ShortName() })
		assert.False(t, slices.Contains(shortNames, "unlink"))
	})

	t.Run("unlink - non-empty file", func(t *testing.T) {
		// create non-empty file
		file, err := fs.OpenFile("/write/unlink", os.O_WRONLY|os.O_CREATE)
		assert.Nil(t, err)
		n, err := file.WriteAt([]byte{0, 1, 2, 3, 4}, 0)
		assert.Nil(t, err)
		assert.Equal(t, 5, n)

		// check it exists in parent dir
		entries, err := fs.ReadDir("/write")
		assert.Nil(t, err)
		shortNames := utils.MapSlice(entries, func(entry fat.DirectoryEntry) string { return entry.ShortName() })
		assert.True(t, slices.Contains(shortNames, "unlink"))

		// unlink
		err = fs.Unlink("/write/unlink")
		assert.Nil(t, err)

		// check it doesn't exist in parent dir
		entries, err = fs.ReadDir("/write")
		assert.Nil(t, err)
		shortNames = utils.MapSlice(entries, func(entry fat.DirectoryEntry) string { return entry.ShortName() })
		assert.False(t, slices.Contains(shortNames, "unlink"))

		// TODO: internal test which test lfn entries properly deleted
		// TODO: internal test which checks the cluster chain is deleted
	})

	t.Run("unlink - lfn", func(t *testing.T) {
		// create empty file
		_, err := fs.OpenFile("/write/a_file_with_a_long_name", os.O_WRONLY|os.O_CREATE)
		assert.Nil(t, err)

		// check it exists in parent dir
		entries, err := fs.ReadDir("/write")
		assert.Nil(t, err)
		longNames := utils.MapSlice(entries, func(entry fat.DirectoryEntry) string { return entry.LongName() })
		assert.True(t, slices.Contains(longNames, "a_file_with_a_long_name"))

		// unlink
		err = fs.Unlink("/write/a_file_with_a_long_name")
		assert.Nil(t, err)

		// check it doesn't exist in parent dir
		entries, err = fs.ReadDir("/write")
		assert.Nil(t, err)
		longNames = utils.MapSlice(entries, func(entry fat.DirectoryEntry) string { return entry.LongName() })
		assert.False(t, slices.Contains(longNames, "a_file_with_a_long_name"))
	})

	t.Run("unlink - not found", func(t *testing.T) {
		err := fs.Unlink("/not_here")
		assert.EqualError(t, err, "no such file or directory /not_here")
	})

	t.Run("unlink - dir", func(t *testing.T) {
		err := fs.Unlink("/write")
		assert.EqualError(t, err, "cannot unlink directory /write")
	})
}

func TestRmdir(t *testing.T) {
	fs := GetFatDiskFs(t)
	defer fs.Close()

	t.Run("rmdir - empty dir", func(t *testing.T) {
		// create empty dir
		err := fs.Mkdir("/write/rmdir/empty")
		assert.Nil(t, err)

		// check it exists in parent dir
		entries, err := fs.ReadDir("/write/rmdir")
		assert.Nil(t, err)
		shortNames := utils.MapSlice(entries, func(entry fat.DirectoryEntry) string { return entry.ShortName() })
		assert.True(t, slices.Contains(shortNames, "empty"))

		// rmdir
		err = fs.Rmdir("/write/rmdir/empty")
		assert.Nil(t, err)

		// check it exists in parent dir
		entries, err = fs.ReadDir("/write/rmdir")
		assert.Nil(t, err)
		shortNames = utils.MapSlice(entries, func(entry fat.DirectoryEntry) string { return entry.ShortName() })
		assert.False(t, slices.Contains(shortNames, "empty"))
	})

	t.Run("rmdir - lfn", func(t *testing.T) {
		// create dir
		err := fs.Mkdir("/write/rmdir/a_dir_with_a_long_name")
		assert.Nil(t, err)

		// check it exists in parent dir
		entries, err := fs.ReadDir("/write/rmdir")
		assert.Nil(t, err)
		longNames := utils.MapSlice(entries, func(entry fat.DirectoryEntry) string { return entry.LongName() })
		assert.True(t, slices.Contains(longNames, "a_dir_with_a_long_name"))

		// rmdir
		err = fs.Rmdir("/write/rmdir/a_dir_with_a_long_name")
		assert.Nil(t, err)

		// check it exists in parent dir
		entries, err = fs.ReadDir("/write/rmdir")
		assert.Nil(t, err)
		longNames = utils.MapSlice(entries, func(entry fat.DirectoryEntry) string { return entry.LongName() })
		assert.False(t, slices.Contains(longNames, "a_dir_with_a_long_name"))
	})

	t.Run("rmdir - non-empty dir", func(t *testing.T) {
		err := fs.Rmdir("/dir")
		assert.EqualError(t, err, "directory /dir is not empty")
	})

	t.Run("rmdir - remove from root dir", func(t *testing.T) {
		err := fs.Mkdir("/rmdir_root")
		assert.Nil(t, err)

		entries, err := fs.ReadDir("/")
		assert.Nil(t, err)
		shortNames := utils.MapSlice(entries, func(entry fat.DirectoryEntry) string { return entry.ShortName() })
		assert.True(t, slices.Contains(shortNames, "RMDIR_~1"))
		longNames := utils.MapSlice(entries, func(entry fat.DirectoryEntry) string { return entry.LongName() })
		assert.True(t, slices.Contains(longNames, "rmdir_root"))

		err = fs.Rmdir("/rmdir_root")
		assert.Nil(t, err)
	})
}

func TestRename(t *testing.T) {
	fs := GetFatDiskFs(t)
	defer fs.Close()

	t.Run("rename - file - same parent", func(t *testing.T) {
		// create empty file
		_, err := fs.OpenFile("/write/rename1.fil", os.O_WRONLY|os.O_CREATE)
		assert.Nil(t, err)

		// rename
		err = fs.Rename("/write/rename1.fil", "/write/rename2.fil")
		assert.Nil(t, err)

		// check it exists in parent dir
		entries, err := fs.ReadDir("/write")
		assert.Nil(t, err)
		shortNames := utils.MapSlice(entries, func(entry fat.DirectoryEntry) string { return entry.ShortName() })
		assert.True(t, slices.Contains(shortNames, "rename2.fil"))

		// rename back
		err = fs.Rename("/write/rename2.fil", "/write/rename1.fil")
		assert.Nil(t, err)
	})

	t.Run("rename - dir - same parent", func(t *testing.T) {
		// create empty dir
		err := fs.Mkdir("/write/rename1.dir")
		assert.Nil(t, err)

		// rename
		err = fs.Rename("/write/rename1.dir", "/write/rename2.dir")
		assert.Nil(t, err)

		// check it exists in parent dir
		entries, err := fs.ReadDir("/write")
		assert.Nil(t, err)
		shortNames := utils.MapSlice(entries, func(entry fat.DirectoryEntry) string { return entry.ShortName() })
		assert.True(t, slices.Contains(shortNames, "rename2.dir"))

		// rename back
		err = fs.Rename("/write/rename2.dir", "/write/rename1.dir")
		assert.Nil(t, err)
	})

	t.Run("rename - file - different parent", func(t *testing.T) {
		err := fs.Mkdir("/write/rename")
		assert.Nil(t, err)

		// create empty file
		_, err = fs.OpenFile("/write/r1", os.O_WRONLY|os.O_CREATE)
		assert.Nil(t, err)

		// rename
		err = fs.Rename("/write/r1", "/write/rename/r1")
		assert.Nil(t, err)

		// check not exists in old parent
		entries, err := fs.ReadDir("/write")
		assert.Nil(t, err)
		shortNames := utils.MapSlice(entries, func(entry fat.DirectoryEntry) string { return entry.ShortName() })
		assert.False(t, slices.Contains(shortNames, "r1"))
		// check exists in new parent
		entries, err = fs.ReadDir("/write/rename")
		assert.Nil(t, err)
		shortNames = utils.MapSlice(entries, func(entry fat.DirectoryEntry) string { return entry.ShortName() })
		assert.True(t, slices.Contains(shortNames, "r1"))

		// rename back
		err = fs.Rename("/write/rename/r1", "/write/r1")
		assert.Nil(t, err)
	})

	t.Run("rename - dir - different parent", func(t *testing.T) {
		err := fs.Mkdir("/write/rename")
		assert.Nil(t, err)

		// create empty dir
		err = fs.Mkdir("/write/r2")
		assert.Nil(t, err)

		// rename
		err = fs.Rename("/write/r2", "/write/rename/r2")
		assert.Nil(t, err)

		// check not exists in old parent dir
		entries, err := fs.ReadDir("/write")
		assert.Nil(t, err)
		shortNames := utils.MapSlice(entries, func(entry fat.DirectoryEntry) string { return entry.ShortName() })
		assert.False(t, slices.Contains(shortNames, "r2"))
		// check exists in new parent dir
		entries, err = fs.ReadDir("/write/rename")
		assert.Nil(t, err)
		shortNames = utils.MapSlice(entries, func(entry fat.DirectoryEntry) string { return entry.ShortName() })
		assert.True(t, slices.Contains(shortNames, "r2"))

		// rename back
		err = fs.Rename("/write/rename/r2", "/write/r2")
		assert.Nil(t, err)
	})

	t.Run("rename - to existing file", func(t *testing.T) {
		// create empty files
		_, err := fs.OpenFile("/write/r3.1", os.O_WRONLY|os.O_CREATE)
		assert.Nil(t, err)
		_, err = fs.OpenFile("/write/r3.2", os.O_WRONLY|os.O_CREATE)
		assert.Nil(t, err)

		// check both exist
		entries, err := fs.ReadDir("/write")
		assert.Nil(t, err)
		shortNames := utils.MapSlice(entries, func(entry fat.DirectoryEntry) string { return entry.ShortName() })
		assert.True(t, slices.Contains(shortNames, "r3.1"))
		assert.True(t, slices.Contains(shortNames, "r3.2"))

		// rename
		err = fs.Rename("/write/r3.1", "/write/r3.2")
		assert.Nil(t, err)

		// check only one exists
		entries, err = fs.ReadDir("/write")
		assert.Nil(t, err)
		shortNames = utils.MapSlice(entries, func(entry fat.DirectoryEntry) string { return entry.ShortName() })
		assert.False(t, slices.Contains(shortNames, "r3.1"))
		assert.True(t, slices.Contains(shortNames, "r3.2"))

		// TODO: internal test to check that the cluster chain is deleted from target file
	})

	t.Run("rename - to existing dir", func(t *testing.T) {
		// create empty file
		_, err := fs.OpenFile("/write/r4", os.O_WRONLY|os.O_CREATE)
		assert.Nil(t, err)

		// rename
		err = fs.Rename("/write/r4", "/dir")
		assert.EqualError(t, err, "cannot rename to directory /dir")
	})

	t.Run("rename - try volume id", func(t *testing.T) {
		err := fs.Rename(fmt.Sprintf("/%s", testdata.GetFatDiskVolumeId()), "/NOPE")
		assert.EqualError(t, err, fmt.Sprintf("no such file or directory /%s", testdata.GetFatDiskVolumeId()))
	})
}

func TestVolumeId(t *testing.T) {
	fs := GetFatDiskFs(t)
	defer fs.Close()

	t.Run("get volume id", func(t *testing.T) {
		id, err := fs.GetVolumeId()
		assert.Nil(t, err)
		assert.Equal(t, testdata.GetFatDiskVolumeId(), id)
	})
}
