package nsz

import (
	"context"
	"encoding/binary"
	"errors"
	"io"

	"github.com/acheronfail/nxkit/lib/keys"
	"github.com/acheronfail/nxkit/lib/nca"
	"github.com/klauspost/compress/zstd"
)

const (
	blockExponent = 20
	nczBlockSize  = 1 << blockExponent
)

// CompressBlockNCZ writes independently compressed blocks, the conventional XCZ layout.
func CompressBlockNCZ(ctx context.Context, src nca.NcaReader, size int64, dst io.WriteSeeker, keyset keys.Keys, titleKeys map[[16]byte][]byte, progress ProgressFunc) error {
	return compressNCZ(ctx, src, size, dst, keyset, titleKeys, newProgressCounter(size, progress), func(size int64) (io.WriteCloser, error) {
		return newBlockWriter(dst, size)
	})
}

type blockWriter struct {
	out     io.WriteSeeker
	encoder *zstd.Encoder
	table   []byte
	start   int64
	total   int64
	written int64
	index   int
	pending []byte
	scratch []byte
}

func newBlockWriter(out io.WriteSeeker, size int64) (*blockWriter, error) {
	count := (size + nczBlockSize - 1) / nczBlockSize
	if count > 1<<24 {
		return nil, errors.New("too many NCZ blocks")
	}
	start, err := out.Seek(0, io.SeekCurrent)
	if err != nil {
		return nil, err
	}
	header := make([]byte, 24+count*4)
	copy(header, nczBlockMagic)
	header[8], header[9], header[11] = 2, 1, blockExponent
	binary.LittleEndian.PutUint32(header[12:], uint32(count))
	binary.LittleEndian.PutUint64(header[16:], uint64(size))
	if _, err := out.Write(header); err != nil {
		return nil, err
	}
	encoder, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1))
	if err != nil {
		return nil, err
	}
	return &blockWriter{
		out: out, encoder: encoder, table: header[24:], start: start + 24,
		total: size, pending: make([]byte, 0, nczBlockSize),
	}, nil
}

func (w *blockWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > w.total-w.written {
		return 0, errors.New("NCZ data exceeds the expected input size")
	}
	consumed := 0
	for len(p) > 0 {
		size := min(len(p), nczBlockSize-len(w.pending))
		w.pending = append(w.pending, p[:size]...)
		w.written += int64(size)
		consumed += size
		p = p[size:]
		if len(w.pending) == nczBlockSize || w.written == w.total {
			w.scratch = w.encoder.EncodeAll(w.pending, w.scratch[:0])
			data := w.scratch
			if len(data) >= len(w.pending) {
				data = w.pending
			}
			if _, err := w.out.Write(data); err != nil {
				return consumed, err
			}
			binary.LittleEndian.PutUint32(w.table[w.index:], uint32(len(data)))
			w.index += 4
			w.pending = w.pending[:0]
		}
	}
	return consumed, nil
}

func (w *blockWriter) Close() error {
	if w.encoder == nil {
		return nil
	}
	w.encoder.Close()
	w.encoder = nil
	if w.index != len(w.table) {
		return io.ErrUnexpectedEOF
	}
	end, err := w.out.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	if _, err := w.out.Seek(w.start, io.SeekStart); err != nil {
		return err
	}
	if _, err := w.out.Write(w.table); err != nil {
		return err
	}
	_, err = w.out.Seek(end, io.SeekStart)
	return err
}
