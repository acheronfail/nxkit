package fat_test

import (
	"bytes"
	"io"
	"os"
	"testing"

	"github.com/acheronfail/nxkit/lib/fat"
	"github.com/acheronfail/nxkit/lib/fat/testdata"
	"github.com/acheronfail/nxkit/lib/utils"
	"github.com/stretchr/testify/require"
)

func requireFileContents(t *testing.T, fs fat.FileSystem, path string, want []byte) {
	t.Helper()
	f, err := fs.OpenFile(path, os.O_RDONLY)
	require.NoError(t, err)
	defer f.Close()
	require.Equal(t, int64(len(want)), f.Size())
	got := make([]byte, len(want)+1)
	n, err := f.ReadAt(got, 0)
	require.ErrorIs(t, err, io.EOF)
	require.Equal(t, len(want), n)
	require.Equal(t, want, got[:n])
}

func writeFile(t *testing.T, fs fat.FileSystem, path string, contents []byte) {
	t.Helper()
	f, err := fs.OpenFile(path, os.O_CREATE|os.O_RDWR)
	require.NoError(t, err)
	defer f.Close()
	n, err := f.WriteAt(contents, 0)
	require.NoError(t, err)
	require.Equal(t, len(contents), n)
}

func TestWriteAtPreservesFileTail(t *testing.T) {
	image := testdata.CopyFatDiskImage(t)
	fs := openFixture(t, image, false)
	defer fs.Close()

	const path = "/write/OVERWRITE.BIN"
	clusterSize := int(fs.Info()["bytesPerCluster"].(int64))
	want := bytes.Repeat([]byte{0x5a}, 2*clusterSize+7)
	writeFile(t, fs, path, want)
	f, err := fs.OpenFile(path, os.O_RDWR)
	require.NoError(t, err)

	patch := []byte{1, 2, 3}
	offset := clusterSize - 1
	n, err := f.WriteAt(patch, int64(offset))
	require.NoError(t, err)
	require.Equal(t, len(patch), n)
	require.Equal(t, int64(len(want)), f.Size())
	require.NoError(t, f.Close())
	require.NoError(t, fs.Close())

	copy(want[offset:], patch)
	reopened := openFixture(t, image, true)
	defer reopened.Close()
	requireFileContents(t, reopened, path, want)
}

func TestFileOffsetBounds(t *testing.T) {
	fs := GetFatDiskFs(t)
	defer fs.Close()
	const path = "/write/BOUNDS.BIN"
	want := []byte("keep me")
	writeFile(t, fs, path, want)
	f, err := fs.OpenFile(path, os.O_RDWR)
	require.NoError(t, err)
	defer f.Close()

	n, err := f.ReadAt(make([]byte, 1), -1)
	require.Error(t, err)
	require.Zero(t, n)
	for _, offset := range []int64{-1, 1<<32 - 1, 1<<63 - 1} {
		n, err = f.WriteAt([]byte{42}, offset)
		require.Error(t, err)
		require.Zero(t, n)
	}
	requireFileContents(t, fs, path, want)
}

func TestDotEntriesCannotBeCreatedAtRoot(t *testing.T) {
	fs := GetFatDiskFs(t)
	defer fs.Close()
	before, err := fs.ReadDir("/")
	require.NoError(t, err)
	for _, path := range []string{"/.", "/.."} {
		_, err := fs.OpenFile(path, os.O_CREATE|os.O_RDWR)
		require.Error(t, err)
	}
	require.Error(t, fs.Mkdir("/.."))
	after, err := fs.ReadDir("/")
	require.NoError(t, err)
	require.Equal(t, before, after)
}

func TestLongNamesRoundTripWithDistinctAliases(t *testing.T) {
	image := testdata.CopyFatDiskImage(t)
	fs := openFixture(t, image, false)
	defer fs.Close()

	const dir = "/write/NAMES"
	require.NoError(t, fs.Mkdir(dir))
	names := []string{
		"report spring.txt",
		"report summer.txt",
		"abcdefghijkl😀.txt", // The surrogate pair straddles two long-name slots.
		"MiXeD.txt",
		"lower.TxT",
	}
	for i, name := range names {
		writeFile(t, fs, dir+"/"+name, []byte{byte(i + 1)})
	}
	require.NoError(t, fs.Close())

	reopened := openFixture(t, image, true)
	defer reopened.Close()
	entries, err := reopened.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, len(names)+2)
	aliases := make(map[string]bool)
	for i, entry := range entries[2:] {
		require.Equal(t, names[i], entry.LongName())
		require.False(t, aliases[entry.ShortName()], "duplicate alias %s", entry.ShortName())
		aliases[entry.ShortName()] = true
		want := []byte{byte(i + 1)}
		requireFileContents(t, reopened, dir+"/"+entry.LongName(), want)
		requireFileContents(t, reopened, dir+"/"+entry.ShortName(), want)
	}
}

func TestRenameToSameEntryPreservesData(t *testing.T) {
	fs := GetFatDiskFs(t)
	defer fs.Close()

	const path = "/write/a long source name.bin"
	want := []byte("keep me")
	writeFile(t, fs, path, want)
	require.NoError(t, fs.Rename(path, path))
	requireFileContents(t, fs, path, want)

	entries, err := fs.ReadDir("/write")
	require.NoError(t, err)
	for _, entry := range entries {
		if entry.LongName() == "a long source name.bin" {
			require.NoError(t, fs.Rename(path, "/WRITE/"+entry.ShortName()))
			requireFileContents(t, fs, path, want)
			const renamed = "/write/A Long Source Name.bin"
			require.NoError(t, fs.Rename(path, renamed))
			requireFileContents(t, fs, renamed, want)
			entries, err := fs.ReadDir("/write")
			require.NoError(t, err)
			names := utils.MapSlice(entries, func(entry fat.DirectoryEntry) string { return entry.LongName() })
			require.Contains(t, names, "A Long Source Name.bin")
			require.NotContains(t, names, "a long source name.bin")
			return
		}
	}
	t.Fatal("source entry missing")
}

func TestRenameReplacementDoesNotResurrectDestination(t *testing.T) {
	fs := GetFatDiskFs(t)
	defer fs.Close()

	const dir = "/write/REPLACE"
	require.NoError(t, fs.Mkdir(dir))
	const hole = dir + "/HOLE.BIN"
	const src = dir + "/SOURCE.BIN"
	const dst = dir + "/DEST.BIN"
	writeFile(t, fs, hole, []byte("gap"))
	writeFile(t, fs, src, []byte("new"))
	writeFile(t, fs, dst, []byte("old"))
	require.NoError(t, fs.Unlink(hole))
	require.NoError(t, fs.Rename(src, dst))

	entries, err := fs.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 3) // . and .. plus the replacement.
	require.Equal(t, "DEST.BIN", entries[2].LongName())
	requireFileContents(t, fs, dst, []byte("new"))
	_, err = fs.Stat(src)
	require.Error(t, err)
}

func TestDirectoryCannotMoveIntoItself(t *testing.T) {
	fs := GetFatDiskFs(t)
	defer fs.Close()

	const root = "/write/a directory to keep"
	require.NoError(t, fs.Mkdir(root+"/CHILD"))
	const file = root + "/CHILD/KEEP.BIN"
	writeFile(t, fs, file, []byte("keep me"))
	entries, err := fs.ReadDir("/write")
	require.NoError(t, err)
	for _, entry := range entries {
		if entry.LongName() == "a directory to keep" {
			// Use the short alias to reach the same subtree.
			require.Error(t, fs.Rename(root, "/write/"+entry.ShortName()+"/CHILD/MOVED"))
			requireFileContents(t, fs, file, []byte("keep me"))
			return
		}
	}
	t.Fatal("source directory missing")
}
