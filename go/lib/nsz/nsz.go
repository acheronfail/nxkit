package nsz

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/acheronfail/nxkit/lib/keys"
	"github.com/acheronfail/nxkit/lib/nca"
	"github.com/acheronfail/nxkit/lib/pfs0"
	"github.com/klauspost/compress/zstd"
)

const (
	ncaHeaderSize = 0x4000

	nczSectionMagic = "NCZSECTN"
	nczBlockMagic   = "NCZBLOCK"
)

// ProgressFunc reports bytes processed. A zero total indicates a phase with
// no byte estimate.
type ProgressFunc func(done, total int64)

type progressCounter struct {
	done     int64
	total    int64
	progress ProgressFunc
}

func newProgressCounter(total int64, progress ProgressFunc) *progressCounter {
	if progress != nil {
		progress(0, total)
	}
	return &progressCounter{total: total, progress: progress}
}

func (p *progressCounter) Advance(n int64) {
	if n <= 0 {
		return
	}
	p.done += n
	if p.progress != nil {
		p.progress(min(p.done, p.total), p.total)
	}
}

func (p *progressCounter) Complete() {
	p.done = p.total
	if p.progress != nil {
		p.progress(p.total, p.total)
	}
}

type countingReader struct {
	reader   io.Reader
	progress *progressCounter
}

func (r *countingReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	r.progress.Advance(int64(n))
	return n, err
}

func CompressedPath(path string) (string, error) {
	if !strings.EqualFold(filepath.Ext(path), ".nsp") {
		return "", fmt.Errorf("expected an .nsp file, got %s", filepath.Base(path))
	}
	return strings.TrimSuffix(path, filepath.Ext(path)) + ".nsz", nil
}

func DecompressedPath(path string) (string, error) {
	if !strings.EqualFold(filepath.Ext(path), ".nsz") {
		return "", fmt.Errorf("expected an .nsz file, got %s", filepath.Base(path))
	}
	return strings.TrimSuffix(path, filepath.Ext(path)) + ".nsp", nil
}

func CompressNSPWithProgressContext(ctx context.Context, inPath, outPath string, keyset keys.Keys, progress ProgressFunc) error {
	var titleKeys map[[0x10]byte][]byte
	return transformPFS0(ctx, inPath, outPath, progress, func(fs *pfs0.Pfs0Fs) error {
		var err error
		titleKeys, err = titleKeysFromPFS0(fs, keyset)
		return err
	}, func(ctx context.Context, entry pfs0.Pfs0Entry, out io.Writer, p *progressCounter) (string, error) {
		reader, err := entry.Open()
		if err != nil {
			return "", err
		}
		if !strings.EqualFold(filepath.Ext(entry.Name()), ".nca") {
			_, err := copyWithProgress(ctx, out, reader, int64(entry.Size()), p)
			return entry.Name(), err
		}

		name := strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name())) + ".ncz"
		err = compressNCZWithProgressCounter(ctx, reader, int64(entry.Size()), out, keyset, titleKeys, p)
		return name, err
	})
}

func DecompressNSZWithProgressContext(ctx context.Context, inPath, outPath string, progress ProgressFunc) error {
	return transformPFS0(ctx, inPath, outPath, progress, nil, func(ctx context.Context, entry pfs0.Pfs0Entry, out io.Writer, p *progressCounter) (string, error) {
		reader, err := entry.Open()
		if err != nil {
			return "", err
		}
		if !strings.EqualFold(filepath.Ext(entry.Name()), ".ncz") {
			_, err := copyWithProgress(ctx, out, reader, int64(entry.Size()), p)
			return entry.Name(), err
		}

		name := strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name())) + ".nca"
		err = decompressNCZWithProgressCounter(ctx, reader, out, p)
		return name, err
	})
}

func transformPFS0(ctx context.Context, inPath, outPath string, progress ProgressFunc, prepare func(*pfs0.Pfs0Fs) error, transform func(context.Context, pfs0.Pfs0Entry, io.Writer, *progressCounter) (string, error)) error {
	if filepath.Clean(inPath) == filepath.Clean(outPath) {
		return errors.New("input and output paths must be different")
	}

	in, err := os.Open(inPath)
	if err != nil {
		return err
	}
	defer in.Close()

	stat, err := in.Stat()
	if err != nil {
		return err
	}

	fs, err := pfs0.NewPfs0(in)
	if err != nil {
		return err
	}
	if prepare != nil {
		if err := prepare(fs); err != nil {
			return err
		}
	}

	tmpDir, err := os.MkdirTemp(filepath.Dir(outPath), ".nxkit-nsz-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	counter := newProgressCounter(stat.Size(), progress)
	entries := make([]pfs0.BuildEntry, 0, len(fs.Entries()))
	for i, entry := range fs.Entries() {
		if err := ctx.Err(); err != nil {
			return err
		}

		tmpPath := filepath.Join(tmpDir, fmt.Sprintf("%04d-%s", i, filepath.Base(entry.Name())))
		tmp, err := os.Create(tmpPath)
		if err != nil {
			return err
		}
		name, transformErr := transform(ctx, entry, tmp, counter)
		closeErr := tmp.Close()
		if transformErr != nil {
			return transformErr
		}
		if closeErr != nil {
			return closeErr
		}
		entries = append(entries, pfs0.BuildEntry{Name: name, Path: tmpPath})
	}

	// Transforming entries and writing the final package are separate phases.
	// Signal that the latter has no byte estimate before starting the write.
	if progress != nil {
		progress(0, 0)
	}
	if _, err := pfs0.BuildNewContext(ctx, outPath, entries); err != nil {
		return err
	}
	counter.Complete()
	return nil
}

func titleKeysFromPFS0(fs *pfs0.Pfs0Fs, keyset keys.Keys) (map[[0x10]byte][]byte, error) {
	titleKeys := make(map[[0x10]byte][]byte)
	for _, entry := range fs.Entries() {
		if !strings.EqualFold(filepath.Ext(entry.Name()), ".tik") {
			continue
		}
		reader, err := entry.Open()
		if err != nil {
			return nil, err
		}
		if err := LoadTitleKey(reader, keyset, titleKeys); err != nil {
			return nil, fmt.Errorf("ticket %s: %w", entry.Name(), err)
		}
	}
	return titleKeys, nil
}

// LoadTitleKey reads the fixed fields of a common ticket into titleKeys.
func LoadTitleKey(reader io.Reader, keyset keys.Keys, titleKeys map[[16]byte][]byte) error {
	data, err := io.ReadAll(io.LimitReader(reader, 0x400))
	if err != nil {
		return err
	}
	rightsID, encrypted, generation, err := parseTicket(data)
	if err != nil {
		return err
	}
	if isZero16(rightsID) || isZero(encrypted) {
		return nil
	}
	if generation >= len(keyset.Titlekek) || len(keyset.Titlekek[generation]) != aes.BlockSize {
		return fmt.Errorf("missing titlekek_%02x", generation)
	}
	block, err := aes.NewCipher(keyset.Titlekek[generation])
	if err != nil {
		return err
	}
	titleKey := make([]byte, aes.BlockSize)
	block.Decrypt(titleKey, encrypted)
	titleKeys[rightsID] = titleKey
	return nil
}

func parseTicket(data []byte) ([0x10]byte, []byte, int, error) {
	var rightsID [0x10]byte
	if len(data) < 4 {
		return rightsID, nil, 0, io.ErrUnexpectedEOF
	}

	signatureSizes := map[uint32]int{
		0x010000: 0x200,
		0x010001: 0x100,
		0x010002: 0x3c,
		0x010003: 0x200,
		0x010004: 0x100,
		0x010005: 0x3c,
	}
	signatureType := binary.LittleEndian.Uint32(data[:4])
	signatureSize, ok := signatureSizes[signatureType]
	if !ok {
		return rightsID, nil, 0, fmt.Errorf("invalid signature type 0x%x", signatureType)
	}
	padding := 0x40 - ((signatureSize + 4) % 0x40)
	base := 4 + signatureSize + padding
	if len(data) < base+0x170 {
		return rightsID, nil, 0, io.ErrUnexpectedEOF
	}

	encryptedTitleKey := bytes.Clone(data[base+0x40 : base+0x50])
	copy(rightsID[:], data[base+0x160:base+0x170])

	revision := int(data[base+0x145])
	if revision == 0 {
		revision = int(data[base+0x146])
	}
	if revision > 0 {
		revision--
	}
	return rightsID, encryptedTitleKey, revision, nil
}

func isZero16(value [0x10]byte) bool {
	for _, b := range value {
		if b != 0 {
			return false
		}
	}
	return true
}

func isZero(value []byte) bool {
	for _, b := range value {
		if b != 0 {
			return false
		}
	}
	return true
}

type nczSection struct {
	offset        int64
	size          int64
	cryptType     nca.SectionCryptType
	key           []byte
	counter       [0x10]byte
	compressedKey bool
}

var ErrUnsupportedNCA = errors.New("NCA cannot be compressed as NCZ")

func CompressNCZWithProgressContext(ctx context.Context, src interface {
	io.Reader
	io.ReaderAt
}, srcSize int64, dst io.Writer, keyset keys.Keys, progress ProgressFunc) error {
	return compressNCZWithProgressCounter(ctx, src, srcSize, dst, keyset, nil, newProgressCounter(srcSize, progress))
}

func compressNCZWithProgressCounter(ctx context.Context, src interface {
	io.Reader
	io.ReaderAt
}, srcSize int64, dst io.Writer, keyset keys.Keys, titleKeys map[[0x10]byte][]byte, progress *progressCounter) error {
	return compressNCZ(ctx, src, srcSize, dst, keyset, titleKeys, progress, func(int64) (io.WriteCloser, error) {
		return zstd.NewWriter(dst, zstd.WithEncoderLevel(zstd.SpeedDefault))
	})
}

func compressNCZ(ctx context.Context, src nca.NcaReader, srcSize int64, dst io.Writer, keyset keys.Keys, titleKeys map[[16]byte][]byte, progress *progressCounter, newEncoder func(int64) (io.WriteCloser, error)) error {
	if srcSize < ncaHeaderSize {
		return fmt.Errorf("%w: archive is too small", ErrUnsupportedNCA)
	}

	archive, err := nca.NewNcaWithTitleKeys(src, keyset, titleKeys)
	if err != nil {
		return fmt.Errorf("failed to parse NCA: %w", err)
	}

	sections := make([]nczSection, 0)
	for _, section := range archive.Sections() {
		info := nczSection{
			offset:    section.Offset(),
			size:      section.Size(),
			cryptType: section.CryptType(),
			key:       section.Key(),
			counter:   section.Counter(),
		}
		switch info.cryptType {
		case nca.CryptNone:
		case nca.CryptCtr, nca.CryptBktr:
			info.compressedKey = true
			if archive.HasRightsID() && !archive.HasTitleKey() {
				return fmt.Errorf("missing title key for rights ID %x", archive.RightsID())
			}
			if len(info.key) != aes.BlockSize {
				return fmt.Errorf("section at 0x%x has an invalid crypto key", info.offset)
			}
		default:
			return fmt.Errorf("%w: section at 0x%x uses %s", ErrUnsupportedNCA, info.offset, info.cryptType)
		}
		sections = append(sections, info)
	}

	if len(sections) == 0 {
		return fmt.Errorf("%w: archive contains no sections", ErrUnsupportedNCA)
	}

	slices.SortFunc(sections, func(a, b nczSection) int {
		if a.offset < b.offset {
			return -1
		}
		if a.offset > b.offset {
			return 1
		}
		return 0
	})
	if err := validateSections(sections); err != nil {
		return err
	}
	last := sections[len(sections)-1]
	if last.offset+last.size != srcSize || srcSize <= ncaHeaderSize {
		return fmt.Errorf("%w: archive size differs from section extent", ErrUnsupportedNCA)
	}

	header := make([]byte, ncaHeaderSize)
	if _, err := src.ReadAt(header, 0); err != nil {
		return err
	}
	progress.Advance(ncaHeaderSize)
	if _, err := dst.Write(header); err != nil {
		return err
	}
	if err := writeSectionHeader(dst, sections); err != nil {
		return err
	}

	encoder, err := newEncoder(srcSize - ncaHeaderSize)
	if err != nil {
		return err
	}

	defer func() {
		if encoder != nil {
			_ = encoder.Close()
		}
	}()
	for _, section := range logicalSections(sections) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := copyRangeWithProgress(ctx, encoder, src, section.offset, section.size, &section, progress); err != nil {
			return err
		}
	}

	err = encoder.Close()
	encoder = nil
	return err
}

func DecompressNCZWithProgressContext(ctx context.Context, src io.Reader, srcSize int64, dst io.Writer, progress ProgressFunc) error {
	return decompressNCZWithProgressCounter(ctx, io.LimitReader(src, srcSize), dst, newProgressCounter(srcSize, progress))
}

// ExpandedNCZSize reads the section directory without decompressing the entry.
func ExpandedNCZSize(src io.ReaderAt, size int64) (int64, error) {
	if size < ncaHeaderSize {
		return 0, io.ErrUnexpectedEOF
	}
	sections, err := readSectionHeader(io.NewSectionReader(src, ncaHeaderSize, size-ncaHeaderSize))
	if err != nil {
		return 0, err
	}
	last := sections[len(sections)-1]
	return last.offset + last.size, nil
}

func decompressNCZWithProgressCounter(ctx context.Context, src io.Reader, dst io.Writer, progress *progressCounter) error {
	reader := &countingReader{reader: src, progress: progress}

	header := make([]byte, ncaHeaderSize)
	if _, err := io.ReadFull(reader, header); err != nil {
		return err
	}
	if _, err := dst.Write(header); err != nil {
		return err
	}

	sections, err := readSectionHeader(reader)
	if err != nil {
		return err
	}
	peek := make([]byte, len(nczBlockMagic))
	if _, err := io.ReadFull(reader, peek); err != nil {
		return err
	}
	if string(peek) == nczBlockMagic {
		return decompressBlockNCZ(ctx, reader, dst, sections)
	}
	return decompressSolidNCZ(ctx, io.MultiReader(bytes.NewReader(peek), reader), dst, sections)
}

func writeSectionHeader(dst io.Writer, sections []nczSection) error {
	if _, err := dst.Write([]byte(nczSectionMagic)); err != nil {
		return err
	}
	if err := binary.Write(dst, binary.LittleEndian, uint64(len(sections))); err != nil {
		return err
	}
	for _, section := range sections {
		values := []uint64{
			uint64(section.offset),
			uint64(section.size),
			uint64(section.cryptType),
			0,
		}
		for _, value := range values {
			if err := binary.Write(dst, binary.LittleEndian, value); err != nil {
				return err
			}
		}
		var key [0x10]byte
		if section.compressedKey {
			copy(key[:], section.key)
		}
		if _, err := dst.Write(key[:]); err != nil {
			return err
		}
		if _, err := dst.Write(section.counter[:]); err != nil {
			return err
		}
	}
	return nil
}

func readSectionHeader(src io.Reader) ([]nczSection, error) {
	magic := make([]byte, len(nczSectionMagic))
	if _, err := io.ReadFull(src, magic); err != nil {
		return nil, err
	}
	if string(magic) != nczSectionMagic {
		return nil, fmt.Errorf("missing %s header", nczSectionMagic)
	}

	var sectionCount uint64
	if err := binary.Read(src, binary.LittleEndian, &sectionCount); err != nil {
		return nil, err
	}
	if sectionCount > 4096 {
		return nil, fmt.Errorf("unreasonable NCZ section count: %d", sectionCount)
	}

	sections := make([]nczSection, 0, sectionCount)
	for range sectionCount {
		var offset, size, cryptType, padding uint64
		for _, target := range []*uint64{&offset, &size, &cryptType, &padding} {
			if err := binary.Read(src, binary.LittleEndian, target); err != nil {
				return nil, err
			}
		}
		if offset > math.MaxInt64 || size > math.MaxInt64 || cryptType > 255 {
			return nil, errors.New("invalid NCZ section fields")
		}
		section := nczSection{
			offset:    int64(offset),
			size:      int64(size),
			cryptType: nca.SectionCryptType(cryptType),
			key:       make([]byte, 0x10),
		}
		if _, err := io.ReadFull(src, section.key); err != nil {
			return nil, err
		}
		if _, err := io.ReadFull(src, section.counter[:]); err != nil {
			return nil, err
		}
		sections = append(sections, section)
	}

	slices.SortFunc(sections, func(a, b nczSection) int {
		if a.offset < b.offset {
			return -1
		}
		if a.offset > b.offset {
			return 1
		}
		return 0
	})
	return sections, validateSections(sections)
}

func validateSections(sections []nczSection) error {
	if len(sections) == 0 {
		return errors.New("NCZ contains no sections")
	}
	end := int64(0)
	for _, section := range sections {
		if section.offset < end || section.size <= 0 || section.size > math.MaxInt64-section.offset {
			return errors.New("invalid or overlapping NCZ sections")
		}
		switch section.cryptType {
		case nca.CryptNone, nca.CryptCtr, nca.CryptBktr:
		default:
			return fmt.Errorf("unsupported NCZ section crypto type %d", section.cryptType)
		}
		end = section.offset + section.size
	}
	if end <= ncaHeaderSize {
		return errors.New("NCZ contains no data after its header")
	}
	return nil
}

func decompressSolidNCZ(ctx context.Context, compressed io.Reader, dst io.Writer, sections []nczSection) error {
	decoder, err := zstd.NewReader(compressed)
	if err != nil {
		return err
	}
	defer decoder.Close()

	for _, section := range logicalSections(sections) {
		if err := ctx.Err(); err != nil {
			return err
		}
		limited := io.LimitReader(decoder, section.size)
		if err := copyDecodedSection(ctx, dst, limited, section); err != nil {
			return err
		}
	}
	return expectNCZEnd(decoder)
}

func expectNCZEnd(reader io.Reader) error {
	var extra [1]byte
	if _, err := io.ReadFull(reader, extra[:]); err != io.EOF {
		if err != nil {
			return err
		}
		return errors.New("NCZ stream exceeds declared sections")
	}
	return nil
}

type blockHeader struct {
	version             byte
	blockType           byte
	blockSizeExponent   byte
	numberOfBlocks      uint32
	decompressedSize    uint64
	compressedBlockSize []uint32
}

func decompressBlockNCZ(ctx context.Context, src io.Reader, dst io.Writer, sections []nczSection) error {
	sections = logicalSections(sections)
	last := sections[len(sections)-1]
	expandedSize := uint64(last.offset + last.size - ncaHeaderSize)
	block, err := readBlockHeader(src, expandedSize)
	if err != nil {
		return err
	}
	blockSize := int64(1) << block.blockSizeExponent
	decoder, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1))
	if err != nil {
		return err
	}
	defer decoder.Close()

	buffer := make([]byte, 1<<20)
	sectionIndex, pos := 0, int64(ncaHeaderSize)
	for i, compressedSize := range block.compressedBlockSize {
		remaining := min(blockSize, int64(expandedSize)-int64(i)*blockSize)
		if compressedSize == 0 || int64(compressedSize) > remaining {
			return fmt.Errorf("invalid size for NCZ block %d", i)
		}
		stored := &io.LimitedReader{R: src, N: int64(compressedSize)}
		var data io.Reader = stored
		compressed := int64(compressedSize) < remaining
		if compressed {
			if err := decoder.Reset(stored); err != nil {
				return err
			}
			data = decoder
		}
		for remaining > 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
			section := sections[sectionIndex]
			sectionEnd := section.offset + section.size
			count := min(remaining, sectionEnd-pos, int64(len(buffer)))
			if _, err := io.ReadFull(data, buffer[:count]); err != nil {
				return fmt.Errorf("NCZ block %d: %w", i, err)
			}
			if err := writeDecodedPart(dst, buffer[:count], section, pos); err != nil {
				return err
			}
			pos += count
			remaining -= count
			if pos == sectionEnd {
				sectionIndex++
			}
		}
		if compressed {
			if err := expectNCZEnd(decoder); err != nil {
				return fmt.Errorf("NCZ block %d: %w", i, err)
			}
		}
		if stored.N != 0 {
			return fmt.Errorf("NCZ block %d ended before its stored size", i)
		}
	}
	return expectNCZEnd(src)
}

func readBlockHeader(src io.Reader, expandedSize uint64) (blockHeader, error) {
	var fixed [16]byte
	if _, err := io.ReadFull(src, fixed[:]); err != nil {
		return blockHeader{}, err
	}
	block := blockHeader{
		version:           fixed[0],
		blockType:         fixed[1],
		blockSizeExponent: fixed[3],
		numberOfBlocks:    binary.LittleEndian.Uint32(fixed[4:8]),
		decompressedSize:  binary.LittleEndian.Uint64(fixed[8:16]),
	}
	if block.version != 2 || block.blockType > 1 || block.blockSizeExponent < 14 || block.blockSizeExponent > 32 {
		return blockHeader{}, errors.New("unsupported NCZ block format")
	}
	size := uint64(1) << block.blockSizeExponent
	if block.decompressedSize != expandedSize || uint64(block.numberOfBlocks) != (expandedSize+size-1)/size {
		return blockHeader{}, errors.New("NCZ block directory does not match the declared sections")
	}
	if block.numberOfBlocks > 1<<24 {
		return blockHeader{}, fmt.Errorf("unreasonable NCZ block count: %d", block.numberOfBlocks)
	}
	block.compressedBlockSize = make([]uint32, block.numberOfBlocks)
	for i := range block.compressedBlockSize {
		if err := binary.Read(src, binary.LittleEndian, &block.compressedBlockSize[i]); err != nil {
			return blockHeader{}, err
		}
	}
	return block, nil
}

func logicalSections(sections []nczSection) []nczSection {
	out := make([]nczSection, 0, len(sections)+1)
	end := int64(ncaHeaderSize)
	for _, section := range sections {
		next := section.offset + section.size
		if next <= end {
			continue
		}
		if section.offset > end {
			out = append(out, nczSection{offset: end, size: section.offset - end, cryptType: nca.CryptNone})
		}
		section.offset = max(end, section.offset)
		section.size = next - section.offset
		out = append(out, section)
		end = next
	}
	return out
}

func copyDecodedSection(ctx context.Context, dst io.Writer, src io.Reader, section nczSection) error {
	buf := make([]byte, 1024*1024)
	pos := section.offset
	remaining := section.size
	for remaining > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		readSize := min(int64(len(buf)), remaining)
		n, err := io.ReadFull(src, buf[:readSize])
		if err != nil {
			return err
		}
		if err := writeDecodedPart(dst, buf[:n], section, pos); err != nil {
			return err
		}
		pos += int64(n)
		remaining -= int64(n)
	}
	return nil
}

func writeDecodedPart(dst io.Writer, data []byte, section nczSection, pos int64) error {
	if section.cryptType == nca.CryptCtr || section.cryptType == nca.CryptBktr {
		var err error
		data, err = cryptCTR(data, section.key, section.counter, pos)
		if err != nil {
			return err
		}
	}
	_, err := dst.Write(data)
	return err
}

func copyRangeWithProgress(ctx context.Context, dst io.Writer, src io.ReaderAt, off, size int64, section *nczSection, progress *progressCounter) (int64, error) {
	var reader io.Reader = io.NewSectionReader(src, off, size)
	if section != nil && (section.cryptType == nca.CryptCtr || section.cryptType == nca.CryptBktr) {
		block, err := aes.NewCipher(section.key)
		if err != nil {
			return 0, err
		}
		iv := ctrForOffset(section.counter, off)
		reader = &streamSectionReader{
			reader: io.NewSectionReader(src, off, size),
			stream: cipher.NewCTR(block, iv),
		}
	}
	return copyWithProgress(ctx, dst, reader, size, progress)
}

type streamSectionReader struct {
	reader io.Reader
	stream cipher.Stream
}

func (r *streamSectionReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	if n > 0 {
		r.stream.XORKeyStream(p[:n], p[:n])
	}
	return n, err
}

func copyWithProgress(ctx context.Context, dst io.Writer, src io.Reader, size int64, progress *progressCounter) (int64, error) {
	buf := make([]byte, 1024*1024)
	var copied int64
	for copied < size {
		if err := ctx.Err(); err != nil {
			return copied, err
		}
		readSize := min(int64(len(buf)), size-copied)
		n, readErr := src.Read(buf[:readSize])
		if n > 0 {
			written, writeErr := dst.Write(buf[:n])
			if writeErr != nil {
				return copied, writeErr
			}
			if written != n {
				return copied, io.ErrShortWrite
			}
			copied += int64(written)
			progress.Advance(int64(written))
		}
		if readErr != nil {
			if readErr == io.EOF && copied == size {
				break
			}
			return copied, readErr
		}
	}
	return copied, nil
}

func cryptCTR(data []byte, key []byte, counter [0x10]byte, offset int64) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	out := bytes.Clone(data)
	cipher.NewCTR(block, ctrForOffset(counter, offset)).XORKeyStream(out, out)
	return out, nil
}

func ctrForOffset(counter [0x10]byte, offset int64) []byte {
	iv := bytes.Clone(counter[:])
	binary.BigEndian.PutUint64(iv[8:], uint64(offset)>>4)
	return iv
}
