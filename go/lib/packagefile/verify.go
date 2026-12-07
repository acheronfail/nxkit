package packagefile

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"

	"github.com/acheronfail/nxkit/lib/nsz"
)

type Verification struct {
	HFSMatches, ContentMatches int
	MissingDelta               int
	Problems                   []string
}

func (image *Image) Verify(ctx context.Context, meta Metadata) (Verification, error) {
	var result Verification
	if image.card != nil {
		card := image.card
		if card.rootHash != [32]byte{} {
			headerSize := le.Uint64(card.header[rootLengthOffset:])
			rootOffset := le.Uint64(card.header[rootAddressOffset:])
			if rootOffset != uint64(card.rootOffset-card.base) || headerSize != uint64(card.rootSize) {
				result.Problems = append(result.Problems, "Game-card header references a different root HFS0 layout.")
			} else if err := image.verifyRegion(ctx, card.rootOffset, card.rootSize, card.rootHash, true, "Root HFS0 header", &result); err != nil {
				return result, err
			}
		}
		for _, part := range card.partitions {
			if err := image.verifyHFS(ctx, part.entry, &result); err != nil {
				return result, err
			}
		}
		for _, entry := range image.Entries {
			if err := image.verifyHFS(ctx, entry, &result); err != nil {
				return result, err
			}
		}
	}

	type contentKey struct{ partition, id string }
	index := make(map[contentKey][]Entry)
	for _, entry := range image.Entries {
		if !hasExtension(entry.Name, ".nca") && !hasExtension(entry.Name, ".ncz") {
			continue
		}
		if id := contentID(entry.Name); id != "" {
			k := contentKey{entry.Partition, id}
			index[k] = append(index[k], entry)
		}
	}
	digests := make(map[Entry][32]byte)
	for _, title := range meta.Titles {
		for _, record := range title.Contents {
			if err := ctx.Err(); err != nil {
				return result, err
			}
			id := hex.EncodeToString(record.NCAID[:])
			options := index[contentKey{title.Partition, id}]
			switch len(options) {
			case 0:
				if record.Type == 6 {
					result.MissingDelta++
					continue
				}
				result.Problems = append(result.Problems, fmt.Sprintf("%016X is missing content %s", title.TitleID, id))
				continue
			case 1:
			default:
				result.Problems = append(result.Problems, fmt.Sprintf("%s has multiple matching content entries", id))
				continue
			}
			entry := options[0]
			if entry.ExpandedSize != record.ByteSize() {
				result.Problems = append(result.Problems, entry.Name+" size differs from CNMT")
				continue
			}
			if !record.HasHash() {
				continue
			}
			digest, ok := digests[entry]
			if !ok {
				h := sha256.New()
				if hasExtension(entry.Name, ".ncz") {
					if err := nsz.DecompressNCZWithProgressContext(ctx, image.reader(entry), entry.StoredSize, h, nil); err != nil {
						if ctx.Err() != nil {
							return result, ctx.Err()
						}
						result.Problems = append(result.Problems, fmt.Sprintf("%s: %v", entry.Name, err))
						continue
					}
				} else if n, err := copyContext(ctx, h, image.reader(entry)); err != nil {
					return result, err
				} else if n != entry.StoredSize {
					return result, io.ErrUnexpectedEOF
				}
				copy(digest[:], h.Sum(nil))
				digests[entry] = digest
			}
			if digest != record.Hash {
				result.Problems = append(result.Problems, entry.Name+" SHA-256 differs from CNMT")
				continue
			}
			result.ContentMatches++
		}
	}
	return result, image.source.CheckUnchanged()
}

func (image *Image) verifyHFS(ctx context.Context, entry Entry, result *Verification) error {
	if entry.hashSize == 0 {
		return nil
	}
	name := entry.Name
	if entry.Partition != "" {
		name = entry.Partition + "/" + name
	}
	return image.verifyRegion(ctx, entry.offset, entry.hashSize, entry.hash, entry.Partition == "", name, result)
}

func (image *Image) verifyRegion(ctx context.Context, offset, size int64, expected [32]byte, regional bool, label string, result *Verification) error {
	h := sha256.New()
	n, err := copyContext(ctx, h, io.NewSectionReader(image.source, offset, size))
	if err != nil {
		return err
	}
	if n != size {
		return io.ErrUnexpectedEOF
	}
	actual := h.Sum(nil)
	// Chinese game cards can append the compatibility byte to partition header hashes.
	if regional && [32]byte(actual) != expected {
		_, _ = h.Write([]byte{1})
		actual = h.Sum(nil)
	}
	if [32]byte(actual) != expected {
		result.Problems = append(result.Problems, label+" HFS0 hash mismatch")
	} else {
		result.HFSMatches++
	}
	return nil
}

func (image *Image) SHA256(ctx context.Context) ([32]byte, error) {
	var digest [32]byte
	h := sha256.New()
	n, err := copyContext(ctx, h, io.NewSectionReader(image.source, 0, image.Size))
	if err != nil {
		return digest, err
	}
	if n != image.Size {
		return digest, io.ErrUnexpectedEOF
	}
	copy(digest[:], h.Sum(nil))
	return digest, image.source.CheckUnchanged()
}

func (image *Image) CompareSHA256(ctx context.Context, referencePath string) (bool, error) {
	other, err := Open(referencePath)
	if err != nil {
		return false, err
	}
	defer other.Close()
	if other.Format != image.Format {
		return false, errors.New("choose an original package in the same format")
	}
	sha, err := image.SHA256(ctx)
	if err != nil {
		return false, err
	}
	reference, err := other.SHA256(ctx)
	return sha == reference, err
}

// Summary reports integrity checks separately from an original-image comparison.
func (v Verification) Summary() []string {
	lines := []string{fmt.Sprintf("%d HFS0 regions matched   •   %d CNMT content hashes matched", v.HFSMatches, v.ContentMatches)}
	if v.MissingDelta > 0 {
		lines = append(lines, fmt.Sprintf("Optional delta references absent: %d", v.MissingDelta))
	}
	if len(v.Problems) > 0 {
		lines = append(lines, v.Problems...)
	}
	return lines
}
