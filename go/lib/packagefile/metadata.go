package packagefile

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/acheronfail/nxkit/lib/cnmt"
	"github.com/acheronfail/nxkit/lib/keys"
	"github.com/acheronfail/nxkit/lib/nca"
	"github.com/acheronfail/nxkit/lib/nsz"
	"github.com/acheronfail/nxkit/lib/pfs0"
)

const maxMetadataSize = 32 << 20

type Title struct {
	cnmt.Metadata
	Partition string
}

type Metadata struct {
	Titles           []Title
	Warnings         []string
	EncryptedSkipped int
}

func (image *Image) ReadMetadata(ctx context.Context, keyset *keys.Keys) (Metadata, error) {
	var result Metadata
	titleKeys := make(map[[16]byte][]byte)
	if keyset != nil {
		for _, entry := range image.Entries {
			if hasExtension(entry.Name, ".tik") {
				if err := nsz.LoadTitleKey(image.reader(entry), *keyset, titleKeys); err != nil {
					result.Warnings = append(result.Warnings, fmt.Sprintf("%s: %v", entry.Name, err))
				}
			}
		}
	}
	for _, entry := range image.Entries {
		if err := ctx.Err(); err != nil {
			return Metadata{}, err
		}
		name := strings.ToLower(entry.Name)
		switch {
		case strings.HasSuffix(name, ".cnmt"):
			title, err := readCNMT(image.reader(entry), entry.StoredSize)
			if err != nil {
				result.Warnings = append(result.Warnings, fmt.Sprintf("%s: %v", entry.Name, err))
				continue
			}
			result.Titles = append(result.Titles, Title{Metadata: title, Partition: entry.Partition})
		case strings.HasSuffix(name, ".cnmt.nca"), strings.HasSuffix(name, ".cnmt.ncz"):
			// Plaintext homebrew NCA headers can be read without a loaded keyset.
			readKeys := keys.Keys{}
			if keyset != nil {
				readKeys = *keyset
			} else {
				var magic [4]byte
				if _, err := image.reader(entry).ReadAt(magic[:], 0x200); err != nil || string(magic[:]) != "NCA3" {
					result.EncryptedSkipped++
					continue
				}
			}
			titles, err := image.readMetaNCA(ctx, entry, readKeys, titleKeys)
			if err != nil {
				result.Warnings = append(result.Warnings, fmt.Sprintf("%s: %v", entry.Name, err))
			}
			result.Titles = append(result.Titles, titles...)
		}
	}
	return result, image.source.CheckUnchanged()
}

func readCNMT(reader io.Reader, size int64) (cnmt.Metadata, error) {
	if size < 0 || size > maxMetadataSize {
		return cnmt.Metadata{}, errors.New("invalid CNMT size")
	}
	data, err := io.ReadAll(io.LimitReader(reader, size))
	if err != nil {
		return cnmt.Metadata{}, err
	}
	if int64(len(data)) != size {
		return cnmt.Metadata{}, io.ErrUnexpectedEOF
	}
	return cnmt.Parse(data)
}

func (image *Image) readMetaNCA(ctx context.Context, entry Entry, keyset keys.Keys, titleKeys map[[16]byte][]byte) ([]Title, error) {
	var reader nca.NcaReader = image.reader(entry)
	if hasExtension(entry.Name, ".ncz") {
		if entry.ExpandedSize < 0 || entry.ExpandedSize > maxMetadataSize {
			return nil, errors.New("invalid expanded metadata size")
		}
		var data bytes.Buffer
		if err := nsz.DecompressNCZWithProgressContext(ctx, reader, entry.StoredSize, &data, nil); err != nil {
			return nil, err
		}
		reader = bytes.NewReader(data.Bytes())
	}
	archive, err := nca.NewNcaWithTitleKeys(reader, keyset, titleKeys)
	if err != nil {
		return nil, err
	}
	if archive.HasRightsID() && !archive.HasTitleKey() {
		return nil, errors.New("the metadata archive requires a title key")
	}
	var titles []Title
	var problems error
	for _, section := range archive.Sections() {
		if section.FsType() != nca.SectionFsTypePfs0 {
			continue
		}
		sectionData, err := section.Open()
		if err != nil {
			problems = errors.Join(problems, err)
			continue
		}
		fs, err := pfs0.NewPfs0(sectionData)
		if err != nil {
			problems = errors.Join(problems, err)
			continue
		}
		for _, item := range fs.Entries() {
			if !hasExtension(item.Name(), ".cnmt") {
				continue
			}
			data, err := item.Open()
			if err != nil {
				problems = errors.Join(problems, err)
				continue
			}
			meta, err := readCNMT(data, data.Size())
			if err != nil {
				problems = errors.Join(problems, err)
				continue
			}
			titles = append(titles, Title{Metadata: meta, Partition: entry.Partition})
		}
	}
	if len(titles) == 0 && problems == nil {
		problems = errors.New("no CNMT found")
	}
	return titles, problems
}

func contentID(name string) string {
	stem := strings.TrimSuffix(strings.ToLower(name), strings.ToLower(filepath.Ext(name)))
	stem = strings.TrimSuffix(stem, ".cnmt")
	if len(stem) == 32 {
		if _, err := hex.DecodeString(stem); err == nil {
			return stem
		}
	}
	return ""
}
