package packagefile

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/acheronfail/nxkit/lib/keys"
	"github.com/acheronfail/nxkit/lib/nsz"
)

type ProgressFunc func(done, total int64)

type Conversion struct {
	ChangedEntries int
	InputSize      int64
	OutputSize     int64
}

func CartridgeOutputPath(path string, compress bool) (string, error) {
	input, output := ".xcz", ".xci"
	if compress {
		input, output = output, input
	}
	clean := filepath.Clean(path)
	switch {
	case filepath.Base(clean) == "00":
		clean = filepath.Dir(clean)
	default:
		clean = strings.TrimSuffix(clean, ".00")
	}
	if !hasExtension(clean, input) {
		return "", fmt.Errorf("choose a %s image or its first split part", input)
	}
	return strings.TrimSuffix(clean, filepath.Ext(clean)) + output, nil
}

// ConvertCartridge streams the contents into a new image and rebuilds its HFS0
// directories. Repacking does not preserve the original cartridge padding.
func ConvertCartridge(ctx context.Context, path, destination string, compress bool, keyset keys.Keys, progress ProgressFunc) (Conversion, error) {
	if _, err := CartridgeOutputPath(path, compress); err != nil {
		return Conversion{}, err
	}
	image, err := Open(path)
	if err != nil {
		return Conversion{}, err
	}
	defer image.Close()
	if image.card == nil {
		return Conversion{}, errors.New("expected a game-card image")
	}
	if compress {
		for _, entry := range image.Entries {
			if hasExtension(entry.Name, ".ncz") {
				return Conversion{}, fmt.Errorf("the XCI already contains compressed entry %s", entry.Name)
			}
		}
	} else if len(image.Warnings) != 0 {
		return Conversion{}, errors.New(image.Warnings[0])
	}

	var total int64
	for _, entry := range image.Entries {
		total += entry.StoredSize
	}
	var done int64
	report := func(current int64) {
		if progress != nil {
			progress(done+current, total)
		}
	}
	report(0)
	result := Conversion{InputSize: image.Size}
	err = writeNew(ctx, destination, func(out *os.File) error {
		if _, err := copyContext(ctx, out, io.NewSectionReader(image.source, 0, image.card.rootOffset)); err != nil {
			return err
		}
		rootEntries := make([]Entry, 0, len(image.card.partitions))
		for _, part := range image.card.partitions {
			rootEntries = append(rootEntries, part.entry)
		}
		var secureOffset int64
		root, err := writeHFS(out, rootEntries, func(i int, entry *Entry) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if entry.Name == "secure" {
				secureOffset = entry.offset
			}
			input := image.card.partitions[i]
			if input.entry.StoredSize == 0 {
				entry.hashSize = 0
				return nil
			}
			titleKeys := make(map[[16]byte][]byte)
			if compress {
				for _, file := range input.entries {
					if hasExtension(file.Name, ".tik") {
						if err := nsz.LoadTitleKey(image.reader(file), keyset, titleKeys); err != nil {
							return fmt.Errorf("ticket %s: %w", file.Name, err)
						}
					}
				}
			}
			files := append([]Entry(nil), input.entries...)
			header, err := writeHFS(out, files, func(j int, file *Entry) error {
				source := input.entries[j]
				name, err := convertEntry(ctx, image, source, out, file.offset, compress, keyset, titleKeys, report)
				if err != nil {
					return fmt.Errorf("%s/%s: %w", input.entry.Name, source.Name, err)
				}
				if name != source.Name {
					result.ChangedEntries++
					file.Name = name
				}
				done += source.StoredSize
				report(0)
				file.hashSize = mediaUnit
				return nil
			})
			if err != nil {
				return err
			}
			entry.hashSize = int64(len(header))
			return nil
		})
		if err != nil {
			return err
		}
		end, err := out.Seek(0, io.SeekCurrent)
		if err != nil {
			return err
		}
		if err := image.source.CheckUnchanged(); err != nil {
			return err
		}
		if err := out.Truncate(end); err != nil {
			return err
		}
		if err := writeCardHeader(out, image.card, root, end, secureOffset); err != nil {
			return err
		}
		result.OutputSize = end
		return nil
	})
	if err != nil {
		return Conversion{}, err
	}
	return result, nil
}

func convertEntry(ctx context.Context, image *Image, source Entry, out *os.File, offset int64, compress bool, keyset keys.Keys, titleKeys map[[16]byte][]byte, report func(int64)) (string, error) {
	if !compress && hasExtension(source.Name, ".ncz") {
		if err := nsz.DecompressNCZWithProgressContext(ctx, image.reader(source), source.StoredSize, out, func(done, _ int64) { report(done) }); err != nil {
			return "", err
		}
		end, err := out.Seek(0, io.SeekCurrent)
		if err != nil {
			return "", err
		}
		if end-offset != source.ExpandedSize {
			return "", errors.New("expanded data does not match the NCZ section sizes")
		}
		return source.Name[:len(source.Name)-4] + ".nca", nil
	}
	if compress && source.StoredSize > 0x4000 && hasExtension(source.Name, ".nca") &&
		!strings.HasSuffix(strings.ToLower(source.Name), ".cnmt.nca") {
		err := nsz.CompressBlockNCZ(ctx, image.reader(source), source.StoredSize, out, keyset, titleKeys, func(done, _ int64) { report(done) })
		if err != nil && !errors.Is(err, nsz.ErrUnsupportedNCA) {
			return "", err
		}
		end, seekErr := out.Seek(0, io.SeekCurrent)
		if seekErr != nil {
			return "", seekErr
		}
		if err == nil && end-offset < source.StoredSize {
			return source.Name[:len(source.Name)-4] + ".ncz", nil
		}
		if err := out.Truncate(offset); err != nil {
			return "", err
		}
		if _, err := out.Seek(offset, io.SeekStart); err != nil {
			return "", err
		}
	}
	reader := image.reader(source)
	buffer := progressWriter{out: contextWriter{ctx, out}, report: report}
	n, err := io.Copy(&buffer, reader)
	if err == nil && n != source.StoredSize {
		err = io.ErrUnexpectedEOF
	}
	return source.Name, err
}

type progressWriter struct {
	out    io.Writer
	report func(int64)
	wrote  int64
}

func (w *progressWriter) Write(p []byte) (int, error) {
	n, err := w.out.Write(p)
	w.wrote += int64(n)
	w.report(w.wrote)
	return n, err
}

func alignMedia(n int64) int64 { return (n + mediaUnit - 1) &^ (mediaUnit - 1) }

// writeHFS leaves the output positioned immediately after the padded filesystem.
func writeHFS(out *os.File, entries []Entry, write func(int, *Entry) error) ([]byte, error) {
	start, err := out.Seek(0, io.SeekCurrent)
	if err != nil {
		return nil, err
	}
	stringsOffset := 16 + len(entries)*hfsRecordSize
	rawSize := int64(stringsOffset)
	for _, entry := range entries {
		rawSize += int64(len(entry.Name) + 1)
	}
	header := make([]byte, alignMedia(rawSize))
	copy(header, "HFS0")
	le.PutUint32(header[4:], uint32(len(entries)))
	le.PutUint32(header[8:], uint32(len(header)-stringsOffset))
	data := start + int64(len(header))
	pos := data
	seen := make(map[string]bool, len(entries))
	for i := range entries {
		entry := &entries[i]
		entry.offset = pos
		if _, err := out.Seek(pos, io.SeekStart); err != nil {
			return nil, err
		}
		if err := write(i, entry); err != nil {
			return nil, err
		}
		if seen[entry.Name] {
			return nil, fmt.Errorf("duplicate output entry %q", entry.Name)
		}
		seen[entry.Name] = true
		end, err := out.Seek(0, io.SeekCurrent)
		if err != nil {
			return nil, err
		}
		entry.StoredSize = end - pos
		entry.hashSize = min(entry.hashSize, entry.StoredSize)
		record := header[16+i*hfsRecordSize:]
		le.PutUint64(record, uint64(pos-data))
		le.PutUint64(record[8:], uint64(entry.StoredSize))
		le.PutUint32(record[16:], uint32(stringsOffset-(16+len(entries)*hfsRecordSize)))
		le.PutUint32(record[20:], uint32(entry.hashSize))
		if entry.hashSize > 0 {
			h := sha256.New()
			n, err := io.Copy(h, io.NewSectionReader(out, pos, entry.hashSize))
			if err != nil {
				return nil, err
			}
			if n != entry.hashSize {
				return nil, io.ErrUnexpectedEOF
			}
			copy(record[32:], h.Sum(nil))
		}
		copy(header[stringsOffset:], entry.Name)
		stringsOffset += len(entry.Name) + 1
		pos = alignMedia(end)
	}
	if _, err := out.WriteAt(header, start); err != nil {
		return nil, err
	}
	if _, err := out.Seek(pos, io.SeekStart); err != nil {
		return nil, err
	}
	return header, nil
}

func writeCardHeader(out *os.File, card *gamecard, root []byte, end, secureOffset int64) error {
	header := card.header
	secureSector := (secureOffset - card.base) / mediaUnit
	lastSector := (end-card.base)/mediaUnit - 1
	if secureSector < 0 || lastSector < secureSector || lastSector > 0xffffffff {
		return errors.New("game-card sector address is out of range")
	}
	oldSecure, limit := le.Uint32(header[0x104:]), le.Uint32(header[0x18c:])
	if oldSecure > 0 && limit == oldSecure {
		le.PutUint32(header[0x18c:], uint32(secureSector))
	} else if oldSecure > 1 && limit == oldSecure-1 {
		le.PutUint32(header[0x18c:], uint32(secureSector-1))
	}
	le.PutUint32(header[0x104:], uint32(secureSector))
	le.PutUint32(header[0x118:], uint32(lastSector))
	le.PutUint64(header[rootAddressOffset:], uint64(card.rootOffset-card.base))
	le.PutUint64(header[rootLengthOffset:], uint64(len(root)))
	hash := sha256.Sum256(root)
	copy(header[rootHashOffset:], hash[:])
	if header != card.header {
		clear(header[:0x100])
	}
	_, err := out.WriteAt(header[:], card.base)
	return err
}
