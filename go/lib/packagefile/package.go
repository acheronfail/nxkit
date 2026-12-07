// Package packagefile provides desktop inspection and conversion of Switch packages.
package packagefile

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/acheronfail/nxkit/lib/nsz"
	"github.com/acheronfail/nxkit/lib/pfs0"
	"github.com/acheronfail/nxkit/lib/switchlink"
)

type Entry struct {
	Name, Partition          string
	StoredSize, ExpandedSize int64
	offset, hashSize         int64
	hash                     [32]byte
}

type Image struct {
	Name, Format string
	Size         int64
	Partitions   []string
	Entries      []Entry
	Warnings     []string

	source *switchlink.Package
	card   *gamecard
}

func Open(path string) (*Image, error) {
	source, err := switchlink.OpenPackage(path)
	if err != nil {
		return nil, err
	}
	image := &Image{
		source: source, Name: source.Name, Size: source.Size(),
		Format: strings.ToUpper(strings.TrimPrefix(filepath.Ext(source.Name), ".")),
	}
	if err := image.readDirectory(); err != nil {
		source.Close()
		return nil, err
	}
	return image, nil
}

func (image *Image) addEntries(entries []Entry) {
	for i := range entries {
		entry := &entries[i]
		if !hasExtension(entry.Name, ".ncz") {
			continue
		}
		size, err := nsz.ExpandedNCZSize(image.reader(*entry), entry.StoredSize)
		if err != nil {
			image.Warnings = append(image.Warnings, fmt.Sprintf("%s: %v", entry.Name, err))
			entry.ExpandedSize = -1
			continue
		}
		entry.ExpandedSize = size
	}
	image.Entries = append(image.Entries, entries...)
}

func (image *Image) readDirectory() error {
	switch image.Format {
	case "NSP", "NSZ":
		fs, err := pfs0.NewPfs0(io.NewSectionReader(image.source, 0, image.Size))
		if err != nil {
			return err
		}
		names := make(map[string]bool)
		var entries []Entry
		for _, item := range fs.Entries() {
			name := item.Name()
			if !validName(name) || names[name] {
				return fmt.Errorf("invalid or duplicate package entry %q", name)
			}
			names[name] = true
			reader, err := item.Open()
			if err != nil {
				return err
			}
			_, offset, size := reader.Outer()
			entries = append(entries, Entry{Name: name, offset: offset, StoredSize: size, ExpandedSize: size})
		}
		image.addEntries(entries)
		return nil
	case "XCI", "XCZ":
		card, err := readGamecard(image.source, image.Size, image.Format == "XCZ")
		if err != nil {
			return err
		}
		image.card = card
		for _, partition := range card.partitions {
			image.Partitions = append(image.Partitions, partition.entry.Name)
			image.addEntries(partition.entries)
		}
		return nil
	default:
		return fmt.Errorf("unsupported package format %s", image.Format)
	}
}

func (image *Image) Close() { image.source.Close() }

func (image *Image) reader(entry Entry) *io.SectionReader {
	return io.NewSectionReader(image.source, entry.offset, entry.StoredSize)
}

func (image *Image) Export(ctx context.Context, selected Entry, destination string) error {
	for _, entry := range image.Entries {
		if entry.Name != selected.Name || entry.Partition != selected.Partition {
			continue
		}
		if entry.StoredSize != selected.StoredSize || entry.offset != selected.offset {
			return errors.New("the selected entry changed. Open the package again")
		}
		return writeNew(ctx, destination, func(out *os.File) error {
			if n, err := copyContext(ctx, out, image.reader(entry)); err != nil {
				return err
			} else if n != entry.StoredSize {
				return io.ErrUnexpectedEOF
			}
			return image.source.CheckUnchanged()
		})
	}
	return errors.New("the selected entry is no longer in the package")
}

func hasExtension(name, ext string) bool { return strings.EqualFold(filepath.Ext(name), ext) }

func validName(name string) bool {
	return name != "" && name != "." && name != ".." && len(name) <= 255 &&
		utf8.ValidString(name) && !strings.ContainsAny(name, "/\\:\x00\r\n\t")
}

type contextWriter struct {
	ctx context.Context
	out io.Writer
}

func (w contextWriter) Write(data []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	return w.out.Write(data)
}

func copyContext(ctx context.Context, out io.Writer, in io.Reader) (int64, error) {
	return io.Copy(contextWriter{ctx, out}, in)
}

func writeNew(ctx context.Context, path string, write func(*os.File) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0666)
	if err != nil {
		return err
	}
	err = errors.Join(write(f), ctx.Err(), f.Close())
	if err != nil {
		err = errors.Join(err, os.Remove(path))
	}
	return err
}
