package switchlink

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestCopyAndUpdateUseTheConnectedSession(t *testing.T) {
	s, mux, err := newSession()
	require.NoError(t, err)
	defer s.Close()
	s.peer, s.lastSeen = "192.0.2.1", time.Now()

	dir := t.TempDir()
	file := filepath.Join(dir, "Drop me.txt")
	require.NoError(t, os.WriteFile(file, []byte("contents"), 0600))
	require.ErrorContains(t, s.CopyFile(file, "/switch"), "update NXKit Companion")
	s.device.FileCopy = true
	require.Error(t, s.CopyFile(file, "/switch/../"))
	require.NoError(t, s.CopyFile(file, "sdmc:/switch/testing"))

	request := func(method, path, body, byteRange string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/v1/session/"+s.token+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if byteRange != "" {
			r.Header.Set("Range", byteRange)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	require.Equal(t, "copy 1 8\nswitch/testing/Drop me.txt", request(http.MethodGet, "/poll", "", "").Body.String())
	require.Equal(t, 200, request(http.MethodPost, "/jobs/1/status", "state=running&phase=copy-file", "").Code)
	reply := request(http.MethodGet, "/jobs/1/package", "", "bytes=0-7")
	require.Equal(t, 206, reply.Code)
	require.Equal(t, "contents", reply.Body.String())
	require.Equal(t, 200, request(http.MethodPost, "/jobs/1/status", "state=complete&phase=save-file", "").Code)

	nro := filepath.Join(dir, "update.nro")
	require.NoError(t, os.WriteFile(nro, []byte("bad data"), 0600))
	require.ErrorContains(t, s.UpdateCompanion(nro), "not an NRO")
	header := make([]byte, 32)
	copy(header[16:20], "NRO0")
	require.NoError(t, os.WriteFile(nro, header, 0600))
	require.NoError(t, s.UpdateCompanion(nro))
	require.Equal(t, fmt.Sprintf("update 2 32\n%x", sha256.Sum256(header)), request(http.MethodGet, "/poll", "", "").Body.String())
	require.Equal(t, "update", s.Snapshot().Job.Action)
	require.Equal(t, 200, request(http.MethodPost, "/jobs/2/status", "state=running&phase=copy-file", "").Code)
	require.Equal(t, 200, request(http.MethodPost, "/jobs/2/status", "state=complete&phase=save-file", "").Code)

	require.ErrorContains(t, s.UpdateCompanionData(nil), "not an NRO")
	require.NoError(t, s.UpdateCompanionData(header))
	require.Equal(t, CompanionFilename, s.Snapshot().Job.Name)
	require.Equal(t, fmt.Sprintf("update 3 32\n%x", sha256.Sum256(header)), request(http.MethodGet, "/poll", "", "").Body.String())
	require.Equal(t, 200, request(http.MethodPost, "/jobs/3/status", "state=running&phase=copy-file", "").Code)
	header[16] = 'X'
	reply = request(http.MethodGet, "/jobs/3/package", "", "bytes=16-19")
	require.Equal(t, 206, reply.Code)
	require.Equal(t, "NRO0", reply.Body.String())
}
