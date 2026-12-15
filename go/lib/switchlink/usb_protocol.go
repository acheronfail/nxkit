package switchlink

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	usbFrameMagic  = "NXK1"
	usbGreeting    = "NXU1"
	usbHeaderSize  = 12
	usbMetaLimit   = 2048
	usbChunkSize   = 256 << 10
	usbRangeLimit  = 1 << 20
	usbTransferTTL = 10 * time.Second
)

type usbCable struct {
	read  func(context.Context, []byte) (int, error)
	write func(context.Context, []byte) (int, error)
}

func usbTransfer(ctx context.Context, transfer func(context.Context, []byte) (int, error), data []byte) error {
	for len(data) > 0 {
		size := min(len(data), usbChunkSize)
		timeout, cancel := context.WithTimeout(ctx, usbTransferTTL)
		n, err := transfer(timeout, data[:size])
		cancel()
		if err != nil {
			return err
		}
		if n != size {
			return io.ErrUnexpectedEOF
		}
		data = data[size:]
	}
	return nil
}

func serveUSBCable(ctx context.Context, cable usbCable, handler http.Handler, pairCode string) error {
	if err := usbTransfer(ctx, cable.write, []byte(usbGreeting)); err != nil {
		return err
	}
	var header [usbHeaderSize]byte
	for {
		// The companion can spend time enumerating titles or committing an install.
		// Wait for its next header until libusb reports a disconnect or the user closes the session.
		n, err := cable.read(ctx, header[:])
		if err != nil {
			return err
		}
		if n != len(header) {
			return io.ErrUnexpectedEOF
		}
		metaSize := binary.LittleEndian.Uint32(header[4:8])
		bodySize := binary.LittleEndian.Uint32(header[8:12])
		if string(header[:4]) != usbFrameMagic || metaSize == 0 || metaSize > usbMetaLimit || bodySize > maxCatalog {
			return errors.New("invalid NXKit USB request header")
		}
		metadata := make([]byte, metaSize)
		if err := usbTransfer(ctx, cable.read, metadata); err != nil {
			return err
		}
		body := make([]byte, bodySize)
		if err := usbTransfer(ctx, cable.read, body); err != nil {
			return err
		}
		reply := usbResponse{header: make(http.Header)}
		request, err := requestFromUSB(ctx, string(metadata), body, pairCode)
		if err != nil {
			return err
		}
		handler.ServeHTTP(&reply, request)
		if reply.overflow {
			reply.status = http.StatusRequestEntityTooLarge
			reply.header = make(http.Header)
			reply.body.Reset()
		}
		if err := writeUSBReply(ctx, cable, &reply); err != nil {
			return err
		}
		if reply.header.Get("Connection") == "close" {
			return nil
		}
	}
}

func requestFromUSB(ctx context.Context, metadata string, body []byte, pairCode string) (*http.Request, error) {
	fields := strings.Split(metadata, "\n")
	if len(fields) != 3 || strings.ContainsAny(metadata, "\r\x00") {
		return nil, errors.New("invalid NXKit USB request metadata")
	}
	method, path, ok := strings.Cut(fields[0], " ")
	if !ok || !strings.HasPrefix(path, "/") || strings.ContainsAny(path, " ?#%") ||
		(method != http.MethodGet && method != http.MethodPost) ||
		(method == http.MethodGet && len(body) != 0) {
		return nil, errors.New("invalid NXKit USB request route")
	}
	if method == http.MethodPost && path == "/pair" {
		path = "/v1/pair/" + pairCode
	} else if !strings.HasPrefix(path, "/v1/session/") {
		return nil, errors.New("unknown NXKit USB request route")
	}
	request, err := http.NewRequestWithContext(ctx, method, path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	// The USB-only mux has no TCP listener. Use a fixed peer identity for this cable.
	request.RemoteAddr = "127.0.0.1:1"
	if method == http.MethodGet {
		if fields[1] != "" {
			request.Header.Set("Range", fields[1])
		}
		if fields[2] != "" {
			request.Header.Set("If-Match", fields[2])
		}
	} else {
		request.Header.Set("Content-Type", fields[1])
		if fields[2] != "" {
			request.Header.Set("X-NXKit-Warning", fields[2])
		}
	}
	return request, nil
}

type usbResponse struct {
	header   http.Header
	body     bytes.Buffer
	status   int
	overflow bool
}

func (r *usbResponse) Header() http.Header { return r.header }

func (r *usbResponse) WriteHeader(status int) {
	if r.status == 0 {
		r.status = status
	}
}

func (r *usbResponse) Write(data []byte) (int, error) {
	r.WriteHeader(http.StatusOK)
	if len(data) > usbRangeLimit-r.body.Len() {
		r.overflow = true
		return 0, errors.New("USB response exceeds the range limit")
	}
	return r.body.Write(data)
}

func writeUSBReply(ctx context.Context, cable usbCable, reply *usbResponse) error {
	reply.WriteHeader(http.StatusOK)
	metadata := []byte(fmt.Sprintf("%d\n%s\n%s", reply.status, reply.header.Get("Content-Range"), reply.header.Get("ETag")))
	var header [usbHeaderSize]byte
	copy(header[:4], usbFrameMagic)
	binary.LittleEndian.PutUint32(header[4:8], uint32(len(metadata)))
	binary.LittleEndian.PutUint32(header[8:12], uint32(reply.body.Len()))
	for _, data := range [][]byte{header[:], metadata, reply.body.Bytes()} {
		if err := usbTransfer(ctx, cable.write, data); err != nil {
			return err
		}
	}
	return nil
}
