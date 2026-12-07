package switchlink

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/gousb"
	"github.com/stretchr/testify/require"
)

func TestUSBCompanionSharesCatalogAndInstallSession(t *testing.T) {
	session, mux, err := newSession()
	require.NoError(t, err)
	defer session.Close()

	host, companion := net.Pipe()
	defer host.Close()
	defer companion.Close()
	require.NoError(t, companion.SetDeadline(time.Now().Add(6*time.Second)))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		cable := usbCable{
			read:  func(_ context.Context, data []byte) (int, error) { return host.Read(data) },
			write: func(_ context.Context, data []byte) (int, error) { return host.Write(data) },
		}
		result <- serveUSBCable(ctx, cable, mux, session.pairCode)
	}()

	greeting := make([]byte, len(usbGreeting))
	_, err = io.ReadFull(companion, greeting)
	require.NoError(t, err)
	require.Equal(t, usbGreeting, string(greeting))

	exchange := func(metadata, body string) (string, []byte) {
		t.Helper()
		var header [usbHeaderSize]byte
		copy(header[:4], usbFrameMagic)
		binary.LittleEndian.PutUint32(header[4:8], uint32(len(metadata)))
		binary.LittleEndian.PutUint32(header[8:12], uint32(len(body)))
		_, err := companion.Write(header[:])
		require.NoError(t, err)
		_, err = io.WriteString(companion, metadata)
		require.NoError(t, err)
		for len(body) > 0 {
			n := min(len(body), usbChunkSize)
			_, err = io.WriteString(companion, body[:n])
			require.NoError(t, err)
			body = body[n:]
		}

		_, err = io.ReadFull(companion, header[:])
		require.NoError(t, err)
		require.Equal(t, usbFrameMagic, string(header[:4]))
		metaSize, bodySize := binary.LittleEndian.Uint32(header[4:8]), binary.LittleEndian.Uint32(header[8:12])
		require.LessOrEqual(t, metaSize, uint32(usbMetaLimit))
		require.LessOrEqual(t, bodySize, uint32(usbRangeLimit))
		meta := make([]byte, metaSize)
		payload := make([]byte, bodySize)
		_, err = io.ReadFull(companion, meta)
		require.NoError(t, err)
		_, err = io.ReadFull(companion, payload)
		require.NoError(t, err)
		return string(meta), payload
	}
	const form = "\napplication/x-www-form-urlencoded\n"
	reply, token := exchange("POST /pair"+form, "protocol=1&version=1.2&firmware=21.0.0")
	require.Equal(t, "200\n\n", reply)
	require.Equal(t, session.token, string(token))

	base := "/v1/session/" + string(token)
	reply, poll := exchange("GET "+base+"/poll\n\n", "")
	require.Equal(t, "200\n\n", reply)
	require.Equal(t, "catalog 1", string(poll))
	catalog := "title\t0100000000000000\tFixture\t1\n" +
		strings.Repeat("content\t0100000000000000\t0\tBase\tSD card\n", 8000)
	require.Greater(t, len(catalog), usbChunkSize)
	reply, _ = exchange("POST "+base+"/catalog/1\ntext/plain\n", catalog)
	require.Equal(t, "204\n\n", reply)
	require.Len(t, session.Snapshot().Titles[0].Contents, 8000)

	const offset = int64(1<<32 + 808)
	f, err := os.Create(filepath.Join(t.TempDir(), "fixture.nsz"))
	require.NoError(t, err)
	data := strings.Repeat("range", 1<<17)
	size := int64(len(data))
	_, err = f.WriteAt([]byte(data), offset)
	require.NoError(t, err)
	require.NoError(t, f.Close())
	require.NoError(t, session.Install(f.Name(), "sd"))

	reply, poll = exchange("GET "+base+"/poll\n\n", "")
	require.Equal(t, "200\n\n", reply)
	require.Equal(t, "install 1 sd\nfixture.nsz", string(poll))
	job := base + "/jobs/1"
	reply, state := exchange("POST "+job+"/status"+form, "state=running&phase=write-nca")
	require.Equal(t, "200\n\n", reply)
	require.Equal(t, "continue", string(state))
	reply, content := exchange(fmt.Sprintf("GET %s/package\nbytes=%d-%d\n", job, offset, offset+size-1), "")
	require.Equal(t, fmt.Sprintf("206\nbytes %d-%d/%d\n\"package-1\"", offset, offset+size-1, offset+size), reply)
	require.Equal(t, data, string(content))

	session.Cancel()
	_, state = exchange("POST "+job+"/status"+form, "state=running&phase=write-nca")
	require.Equal(t, "cancel", string(state))
	reply, _ = exchange("POST "+job+"/status"+form, "state=canceled")
	require.Equal(t, "200\n\n", reply)
	require.Equal(t, "canceled", session.Snapshot().Job.State)

	require.NoError(t, session.Install(f.Name(), "sd"))
	reply, _ = exchange("GET "+base+"/poll\n\n", "")
	require.Equal(t, "200\n\n", reply)
	_, _ = exchange("POST "+base+"/jobs/2/status"+form, "state=running&phase=write-nca")
	require.NoError(t, companion.Close())
	session.usbDisconnected(<-result)
	snapshot := session.Snapshot()
	require.False(t, snapshot.Connected)
	require.False(t, snapshot.Paired)
	require.Empty(t, snapshot.Titles)
	require.Equal(t, "failed", snapshot.Job.State)
	require.Contains(t, snapshot.Job.Message, "before the Switch confirmed")
}

func TestUSBDescriptorMustMatchCompanionInterface(t *testing.T) {
	desc := &gousb.DeviceDesc{Vendor: companionVID, Product: companionPID}
	require.Nil(t, usbSetting(desc))
	desc.Configs = map[int]gousb.ConfigDesc{
		1: {Number: 1, Interfaces: []gousb.InterfaceDesc{{AltSettings: []gousb.InterfaceSetting{
			{Class: companionClass, SubClass: 0xff, Protocol: 0xff, Endpoints: map[gousb.EndpointAddress]gousb.EndpointDesc{
				0x81: {TransferType: gousb.TransferTypeBulk},
				0x01: {TransferType: gousb.TransferTypeBulk},
			}},
		}}}},
	}
	require.Nil(t, usbSetting(desc), "a generic homebrew USB interface must be ignored")
	setting := &desc.Configs[1].Interfaces[0].AltSettings[0]
	setting.SubClass = companionSubclass
	setting.Protocol = companionProtocol
	require.NotNil(t, usbSetting(desc))
	desc.Product = 0x7321
	require.Nil(t, usbSetting(desc))
}

func usbSetting(desc *gousb.DeviceDesc) *gousb.InterfaceSetting {
	_, setting := companionInterface(desc)
	return setting
}
