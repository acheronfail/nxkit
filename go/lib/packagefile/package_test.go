package packagefile

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/acheronfail/nxkit/lib/cnmt"
	"github.com/acheronfail/nxkit/lib/keys"
	"github.com/acheronfail/nxkit/lib/pfs0"
	"github.com/acheronfail/nxkit/lib/xtsn"
	"github.com/stretchr/testify/require"
)

func TestCartridgeRoundTrip(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	xci := filepath.Join(dir, "full.xci")
	xcz := filepath.Join(dir, "compressed.xcz")
	repacked := filepath.Join(dir, "repacked.xci")

	keyset := keys.Keys{
		HeaderKey:             append(bytes.Repeat([]byte{1}, 16), bytes.Repeat([]byte{2}, 16)...),
		KeyAreaKeyApplication: [][]byte{nil, nil, bytes.Repeat([]byte{3}, 16)},
	}
	payload := bytes.Repeat([]byte("compressible!"), (2<<20)/13)
	payload = append(payload, make([]byte, (2<<20)-len(payload))...)
	random := rand.NewChaCha8([32]byte{1})
	_, err := random.Read(payload[1<<20:])
	require.NoError(t, err)
	program := encryptedNCA(t, payload, keyset, 1)
	randomData := make([]byte, 64<<10)
	_, err = random.Read(randomData)
	require.NoError(t, err)
	opaque := encryptedNCA(t, randomData, keyset, 1)

	var id [16]byte
	copy(id[:], bytes.Repeat([]byte{0x11}, 16))
	baseName := hex.EncodeToString(id[:])
	record := cnmt.ContentRecord{Hash: sha256.Sum256(program), NCAID: id, Type: cnmt.ContentTypeProgram}
	var size [8]byte
	binary.LittleEndian.PutUint64(size[:], uint64(len(program)))
	copy(record.Size[:], size[:])
	meta, err := cnmt.BuildApplication(0x0101234567890000, []cnmt.ContentRecord{record})
	require.NoError(t, err)
	exefs := filepath.Join(dir, "meta.pfs")
	_, err = pfs0.Build(exefs, []pfs0.BuildEntry{{Name: "title.cnmt", Data: meta}})
	require.NoError(t, err)
	exefsBytes, err := os.ReadFile(exefs)
	require.NoError(t, err)
	metaNCA := encryptedNCA(t, exefsBytes, keyset, 1)

	input := fixtureCard(0x1000, 0xf000, []fixtureFile{
		{"normal", fixtureHFS(nil, true, true, nil)},
		{"logo", fixtureHFS([]fixtureFile{{"logo.dat", []byte("logo")}}, true, true, nil)},
		{"update", fixtureHFS([]fixtureFile{{"system.dat", []byte("system data")}}, true, true, nil)},
		{"secure", fixtureHFS([]fixtureFile{
			{baseName + ".nca", program}, {"opaque.nca", opaque}, {"title.cnmt.nca", metaNCA},
		}, true, true, nil)},
	}, 4096, true)
	require.NoError(t, os.WriteFile(xci, input, 0600))
	split := filepath.Join(dir, "split.xci")
	require.NoError(t, os.Mkdir(split, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(split, "00"), input[:0x10201], 0600))
	require.NoError(t, os.WriteFile(filepath.Join(split, "01"), input[0x10201:], 0600))

	original, err := Open(split)
	require.NoError(t, err)
	defer original.Close()
	metaInfo, err := original.ReadMetadata(ctx, nil)
	require.NoError(t, err)
	require.Equal(t, 1, metaInfo.EncryptedSkipped)
	require.Empty(t, metaInfo.Titles)

	stats, err := ConvertCartridge(ctx, split, xcz, true, keyset, nil)
	require.NoError(t, err)
	require.Equal(t, 1, stats.ChangedEntries)
	require.Less(t, stats.OutputSize, stats.InputSize)
	compressed, err := Open(xcz)
	require.NoError(t, err)
	defer compressed.Close()
	require.Equal(t, []string{"normal", "logo", "update", "secure"}, compressed.Partitions)
	require.Len(t, compressed.Entries, 5)
	require.Equal(t, baseName+".ncz", compressed.Entries[2].Name)
	require.EqualValues(t, len(program), compressed.Entries[2].ExpandedSize)
	require.Equal(t, "opaque.nca", compressed.Entries[3].Name)
	metaInfo, err = compressed.ReadMetadata(ctx, &keyset)
	require.NoError(t, err)
	require.Empty(t, metaInfo.Warnings)
	require.Len(t, metaInfo.Titles, 1)
	require.Equal(t, uint64(0x0101234567890000), metaInfo.Titles[0].TitleID)
	result, err := compressed.Verify(ctx, metaInfo)
	require.NoError(t, err)
	require.Empty(t, result.Problems)
	require.Equal(t, 1, result.ContentMatches)
	require.Equal(t, 10, result.HFSMatches)

	saved := filepath.Join(dir, "exported.ncz")
	require.NoError(t, compressed.Export(ctx, compressed.Entries[2], saved))
	require.ErrorIs(t, compressed.Export(ctx, compressed.Entries[2], saved), os.ErrExist)
	exported, err := os.ReadFile(saved)
	require.NoError(t, err)
	require.Equal(t, "NCZBLOCK", string(exported[0x4000+16+64:][:8]))

	stats, err = ConvertCartridge(ctx, xcz, repacked, false, keys.Keys{}, nil)
	require.NoError(t, err)
	require.Equal(t, 1, stats.ChangedEntries)
	restored, err := Open(repacked)
	require.NoError(t, err)
	defer restored.Close()
	for i, entry := range original.Entries {
		require.Equal(t, entry.Name, restored.Entries[i].Name)
		want, err := io.ReadAll(original.reader(entry))
		require.NoError(t, err)
		got, err := io.ReadAll(restored.reader(restored.Entries[i]))
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
	rebuilt, err := os.ReadFile(repacked)
	require.NoError(t, err)
	require.Equal(t, input[:0x1000], rebuilt[:0x1000])
	match, err := restored.CompareSHA256(ctx, split)
	require.NoError(t, err)
	require.False(t, match, "original cartridge has trailing padding")
	match, err = restored.CompareSHA256(ctx, repacked)
	require.NoError(t, err)
	require.True(t, match)

	// A change beyond the HFS0 hashed prefix still fails the full CNMT check.
	rebuilt[restored.Entries[2].offset+0x4000] ^= 1
	tamperedPath := filepath.Join(dir, "tampered.xci")
	require.NoError(t, os.WriteFile(tamperedPath, rebuilt, 0600))
	tampered, err := Open(tamperedPath)
	require.NoError(t, err)
	defer tampered.Close()
	result, err = tampered.Verify(ctx, metaInfo)
	require.NoError(t, err)
	require.Equal(t, 10, result.HFSMatches)
	require.Zero(t, result.ContentMatches)
	require.Equal(t, []string{baseName + ".nca SHA-256 differs from CNMT"}, result.Problems)
}

func TestExpandRepackedXCZWithUpstreamNCZ(t *testing.T) {
	dir := t.TempDir()
	input, output := filepath.Join(dir, "repacked.xcz"), filepath.Join(dir, "expanded.xci")
	block, err := os.ReadFile("../nsz/testdata/upstream_block_tail.hex")
	require.NoError(t, err)
	data, err := hex.DecodeString(strings.Join(strings.Fields(string(block)), ""))
	require.NoError(t, err)
	ncz := append(make([]byte, 0x4000), data...)
	secure := fixtureHFS([]fixtureFile{{"content.ncz", ncz}}, false, false, nil)
	xcz := fixtureCard(0, 0xf000, []fixtureFile{{"secure", secure}}, 0, false)
	// The upstream repacker may leave a stale root address and trim the end of its last partition.
	binary.LittleEndian.PutUint64(xcz[0x130:], 0x10000)
	rootSize := int64(16 + 64 + len("secure") + 1)
	binary.LittleEndian.PutUint64(xcz[0xf000+16+8:], uint64(len(xcz))-0xf000-uint64(rootSize)+16)
	require.NoError(t, os.WriteFile(input, xcz, 0600))

	_, err = ConvertCartridge(context.Background(), input, output, false, keys.Keys{}, nil)
	require.NoError(t, err)
	image, err := Open(output)
	require.NoError(t, err)
	defer image.Close()
	require.Len(t, image.Entries, 1)
	require.Equal(t, "content.nca", image.Entries[0].Name)
	want := append(make([]byte, 0x4000), bytes.Repeat([]byte("UPSTREAM-BLOCK-FIXTURE\n"), 1800)...)
	for i := range 12 * 256 {
		want = append(want, byte(i))
	}
	got, err := io.ReadAll(image.reader(image.Entries[0]))
	require.NoError(t, err)
	require.Equal(t, want, got)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	canceled := filepath.Join(dir, "canceled.xci")
	_, err = ConvertCartridge(ctx, input, canceled, false, keys.Keys{}, func(done, _ int64) {
		if done > 0 {
			cancel()
		}
	})
	require.ErrorIs(t, err, context.Canceled)
	require.NoFileExists(t, canceled)
	_, err = ConvertCartridge(context.Background(), input, output, false, keys.Keys{}, nil)
	require.ErrorIs(t, err, os.ErrExist)
}

func TestInspectRejectsMalformedDirectories(t *testing.T) {
	dir := t.TempDir()
	xci := filepath.Join(dir, "truncated.xci")
	secure := fixtureHFS([]fixtureFile{{"content.dat", []byte("payload")}}, false, false, nil)
	input := fixtureCard(0, 0xf000, []fixtureFile{{"secure", secure}}, 0, false)
	require.NoError(t, os.WriteFile(xci, input[:len(input)-1], 0600))
	_, err := Open(xci)
	require.ErrorContains(t, err, "extends past its container")

	nsp := filepath.Join(dir, "traversal.nsp")
	_, err = pfs0.Build(nsp, []pfs0.BuildEntry{{Name: "not-safe", Data: []byte("test")}})
	require.NoError(t, err)
	data, err := os.ReadFile(nsp)
	require.NoError(t, err)
	copy(data[16+24:], "../x.txt")
	require.NoError(t, os.WriteFile(nsp, data, 0600))
	_, err = Open(nsp)
	require.ErrorContains(t, err, "invalid or duplicate package entry")

	// A malformed split package must fail before opening a synthetic sparse stream.
	first := filepath.Join(dir, "missing.nsz.00")
	require.NoError(t, os.WriteFile(first, []byte("PFS0"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "missing.nsz.02"), []byte("part"), 0600))
	_, err = Open(first)
	require.ErrorContains(t, err, "missing part 01")
}

type fixtureFile struct {
	name string
	data []byte
}

func fixtureHFS(files []fixtureFile, align, hashes bool, span func([]byte) int) []byte {
	headerSize := 16 + 64*len(files)
	for _, file := range files {
		headerSize += len(file.name) + 1
	}
	if align {
		headerSize = (headerSize + 511) / 512 * 512
	}
	data := make([]byte, headerSize)
	copy(data, "HFS0")
	le.PutUint32(data[4:], uint32(len(files)))
	stringsAt := 16 + 64*len(files)
	le.PutUint32(data[8:], uint32(headerSize-stringsAt))
	iName := stringsAt
	for i, file := range files {
		record := data[16+64*i:][:64]
		le.PutUint64(record, uint64(len(data)-headerSize))
		le.PutUint64(record[8:], uint64(len(file.data)))
		le.PutUint32(record[16:], uint32(iName-stringsAt))
		copy(data[iName:], file.name)
		iName += len(file.name) + 1
		if hashes && len(file.data) > 0 {
			size := min(len(file.data), 512)
			if span != nil {
				size = span(file.data)
			}
			le.PutUint32(record[20:], uint32(size))
			hash := sha256.Sum256(file.data[:size])
			copy(record[32:], hash[:])
		}
		data = append(data, file.data...)
		if align {
			data = append(data, make([]byte, (512-len(data)%512)%512)...)
		}
	}
	return data
}

func fixtureCard(base, root int, partitions []fixtureFile, padding int, hashes bool) []byte {
	image := make([]byte, base+root)
	if base != 0 {
		copy(image, "mock card key area")
	}
	copy(image[base+0x100:], "HEAD")
	le.PutUint64(image[base+0x130:], uint64(root))
	directory := fixtureHFS(partitions, hashes, hashes, func(data []byte) int {
		return 16 + int(le.Uint32(data[4:]))*64 + int(le.Uint32(data[8:]))
	})
	headerSize := uint64(16+len(partitions)*64) + uint64(le.Uint32(directory[8:]))
	le.PutUint64(image[base+0x138:], headerSize)
	if hashes {
		digest := sha256.Sum256(directory[:headerSize])
		copy(image[base+0x140:], digest[:])
	}
	image = append(image, directory...)
	return append(image, bytes.Repeat([]byte{0xff}, padding)...)
}

func encryptedNCA(t *testing.T, payload []byte, keyset keys.Keys, fsType byte) []byte {
	t.Helper()
	headerSize := 0x4000
	size := (headerSize + len(payload) + 511) / 512 * 512
	out := make([]byte, size)
	copy(out[0x200:], "NCA3")
	out[0x206], out[0x220] = 2, 3
	le.PutUint64(out[0x208:], uint64(size))
	le.PutUint32(out[0x240:], uint32(headerSize/512))
	le.PutUint32(out[0x244:], uint32(size/512))
	out[0x402], out[0x404] = fsType, 3
	le.PutUint64(out[0x448:], uint64(len(payload)))
	ctrKey := bytes.Repeat([]byte{0x3b}, 16)
	areaKey, err := aes.NewCipher(keyset.KeyAreaKeyApplication[2])
	require.NoError(t, err)
	for i := 0x300; i < 0x340; i += 16 {
		areaKey.Encrypt(out[i:i+16], ctrKey)
	}
	dataKey, err := aes.NewCipher(ctrKey)
	require.NoError(t, err)
	var ctr [16]byte
	binary.BigEndian.PutUint64(ctr[8:], uint64(headerSize/16))
	copy(out[headerSize:], payload)
	cipher.NewCTR(dataKey, ctr[:]).XORKeyStream(out[headerSize:], out[headerSize:])
	headerCipher, err := xtsn.NewXtsnCipher(keyset.HeaderKey[16:], keyset.HeaderKey[:16], 512)
	require.NoError(t, err)
	headerCipher.Encrypt(out[:0xc00], 0)
	return out
}
