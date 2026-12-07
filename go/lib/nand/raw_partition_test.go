package nand

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/acheronfail/nxkit/lib/fat/backend"
	"github.com/diskfs/go-diskfs/partition/gpt"
	"github.com/stretchr/testify/require"
)

func TestReadCAL0(t *testing.T) {
	body := []byte("synthetic calibration body")
	data := make([]byte, 0x40+len(body)+64)
	copy(data, "CAL0")
	binary.LittleEndian.PutUint32(data[4:], 8)
	binary.LittleEndian.PutUint32(data[8:], uint32(len(body)))
	binary.LittleEndian.PutUint16(data[12:], 2)
	binary.LittleEndian.PutUint16(data[14:], 5)
	hash := sha256.Sum256(body)
	copy(data[0x20:], hash[:])
	copy(data[0x40:], body)
	read := func(available []byte) (CAL0Info, error) {
		return ReadCAL0(io.NewSectionReader(bytes.NewReader(available), 0, int64(len(data))))
	}
	info, err := read(data)
	require.NoError(t, err)
	require.Equal(t, CAL0Info{Version: 8, Model: 2, UpdateCount: 5, Size: int64(0x40 + len(body)),
		BodySize: int64(len(body)), BodyHash: hash, BodyHashValid: true}, info)

	data[0x40] ^= 1
	info, err = read(data)
	require.NoError(t, err)
	require.False(t, info.BodyHashValid)
	_, err = read(data[:0x41])
	require.ErrorContains(t, err, "read CAL0 body")
	binary.LittleEndian.PutUint32(data[8:], uint32(len(data)))
	_, err = read(data)
	require.ErrorContains(t, err, "invalid CAL0 body size")
}

func TestOpenPackage2Bounds(t *testing.T) {
	const imageSize = 0x540
	data := make([]byte, 0x8000)
	region := io.NewSectionReader(bytes.NewReader(data), 0, int64(len(data)))
	config, err := ReadBootConfig(region)
	require.NoError(t, err)
	require.True(t, config.Empty)
	_, err = OpenPackage2(region)
	require.ErrorIs(t, err, ErrEmptyPackage2)

	binary.LittleEndian.PutUint32(data[:4], 0x1234)
	config, err = ReadBootConfig(region)
	require.NoError(t, err)
	require.Equal(t, BootConfigInfo{Version: 0x1234}, config)

	image := data[0x4000:]
	binary.LittleEndian.PutUint32(image[0x100:], 0x12345678)
	binary.LittleEndian.PutUint32(image[0x108:], 0x87654321)
	binary.LittleEndian.PutUint32(image[0x10c:], 0x12345678^0x87654321^imageSize)
	image[imageSize] = 0xee
	source, err := OpenPackage2(region)
	require.NoError(t, err)
	contents, err := io.ReadAll(source)
	require.NoError(t, err)
	require.Equal(t, image[:imageSize], contents)

	truncated := io.NewSectionReader(bytes.NewReader(data), 0, 0x4000+imageSize-1)
	_, err = OpenPackage2(truncated)
	require.ErrorContains(t, err, "invalid Package2 size")
}

func TestRestoreRawPartitionRollsBackPartialWrite(t *testing.T) {
	const diskSize = 512 * 128
	path := filepath.Join(t.TempDir(), "dump.bin")
	file, err := os.Create(path)
	require.NoError(t, err)
	t.Cleanup(func() { file.Close() })
	require.NoError(t, file.Truncate(diskSize))
	entry := &gpt.Partition{Index: 1, Start: 40, End: 42, Type: gpt.Type(switchPartitionSpecs[0].TypeGUID), Name: "PRODINFO"}
	table := &gpt.Table{LogicalSectorSize: 512, PhysicalSectorSize: 512, ProtectiveMBR: true, Partitions: []*gpt.Partition{entry}}
	require.NoError(t, table.Write(file, diskSize))
	parsed, err := gpt.Read(file, 512, 512)
	require.NoError(t, err)
	entry = parsed.Partitions[0]
	dump, err := NewDumpBackend(path, false)
	require.NoError(t, err)
	t.Cleanup(func() { dump.Close() })
	before, err := os.ReadFile(path)
	require.NoError(t, err)
	const offset = 40 * 512
	original := before[offset : offset+3*512]
	replacement := bytes.Repeat([]byte{0xab}, len(original))
	writer, err := dump.Writable()
	require.NoError(t, err)
	failing := &failFirstPartitionWrite{WritableFile: writer}
	err = RestoreRawPartition(partitionWriteBackend{Storage: dump, writer: failing}, entry, original, replacement)
	require.ErrorContains(t, err, "the original bytes were restored")
	require.Equal(t, 2, failing.attempts)
	after, err := os.ReadFile(path)
	require.NoError(t, err)
	require.True(t, bytes.Equal(before, after))

	staleOriginal := bytes.Clone(original)
	staleOriginal[0] ^= 1
	require.ErrorContains(t, RestoreRawPartition(dump, entry, staleOriginal, replacement), "partition changed")
	readOnly, err := NewDumpBackend(path, true)
	require.NoError(t, err)
	t.Cleanup(func() { readOnly.Close() })
	require.ErrorIs(t, RestoreRawPartition(readOnly, entry, original, replacement), backend.ErrIncorrectOpenMode)
}

type partitionWriteBackend struct {
	backend.Storage
	writer backend.WritableFile
}

func (b partitionWriteBackend) Writable() (backend.WritableFile, error) { return b.writer, nil }

type failFirstPartitionWrite struct {
	backend.WritableFile
	attempts int
}

func (w *failFirstPartitionWrite) WriteAt(data []byte, offset int64) (int, error) {
	w.attempts++
	if w.attempts == 1 {
		n, err := w.WritableFile.WriteAt(data[:len(data)/2], offset)
		return n, errors.Join(err, io.ErrShortWrite)
	}
	return w.WritableFile.WriteAt(data, offset)
}
