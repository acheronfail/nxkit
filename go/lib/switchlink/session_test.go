package switchlink

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCompanionCatalogAndInstallSession(t *testing.T) {
	session, handler, err := newSession()
	require.NoError(t, err)
	defer session.Close()

	request := func(method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		for key, value := range headers {
			if key == "RemoteAddr" {
				r.RemoteAddr = value
			} else {
				r.Header.Set(key, value)
			}
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	get := func(path string, headers map[string]string) *httptest.ResponseRecorder {
		return request(http.MethodGet, path, "", headers)
	}
	post := func(path, body string) *httptest.ResponseRecorder {
		return request(http.MethodPost, path, body, nil)
	}

	base := "/v1/session/" + session.token
	require.Equal(t, 404, get(base+"/poll", nil).Code, "pairing is required")
	require.Equal(t, 404, post("/v1/pair/incorrect", "protocol=1").Code)
	require.Equal(t, 409, post("/v1/pair/"+session.pairCode, "protocol=9").Code)
	pair := post("/v1/pair/"+session.pairCode, "protocol=1&version=1.0&firmware=21.0.0&mode=application")
	require.Equal(t, 200, pair.Code)
	require.Equal(t, session.token, pair.Body.String())
	require.Equal(t, 404, get(base+"/poll", map[string]string{"RemoteAddr": "192.0.2.5:1234"}).Code)
	require.Equal(t, "catalog 1", get(base+"/poll", nil).Body.String())
	require.Equal(t, 409, post("/v1/pair/"+session.pairCode, "protocol=1").Code)

	catalog := "title\t0100000000000000\tTest title\t1.2\n" +
		"content\t0100000000000000\t0\tBase\tSD card\n" +
		"content\t0100000000000800\t65536\tUpdate\tInternal\n"
	require.Equal(t, 400, post(base+"/catalog/1", "invalid catalog").Code)
	require.Equal(t, 204, post(base+"/catalog/1", catalog).Code)
	snapshot := session.Snapshot()
	require.True(t, snapshot.Connected)
	require.Equal(t, "application", snapshot.Device.Mode)
	require.Len(t, snapshot.Titles, 1)
	require.Len(t, snapshot.Titles[0].Contents, 2)
	require.Equal(t, uint32(65536), snapshot.Titles[0].Contents[1].Version)

	dir := t.TempDir()
	pkg := filepath.Join(dir, "test.nsz")
	require.NoError(t, os.WriteFile(pkg+".00", []byte("abcd"), 0600))
	require.NoError(t, os.WriteFile(pkg+".01", []byte("efgh"), 0600))
	require.NoError(t, session.Install(pkg+".00", "sd"))
	require.Error(t, session.Install(pkg+".00", "nand"), "one active install per device")
	require.Equal(t, "install 1 sd\ntest.nsz", get(base+"/poll", nil).Body.String())

	job := base + "/jobs/1"
	ranges := map[string]string{"Range": "bytes=2-5"}
	require.Equal(t, 404, get(job+"/package", ranges).Code, "install acknowledgement is required")
	ack := post(job+"/status", "state=running&phase=parse")
	require.Equal(t, "continue", ack.Body.String())
	require.False(t, session.Snapshot().Job.Progress.Reported, "older companions can omit progress details")
	require.Equal(t, 400, get(job+"/package", nil).Code, "the console must request a byte range")
	data := get(job+"/package", ranges)
	require.Equal(t, 206, data.Code)
	require.Equal(t, "bytes 2-5/8", data.Header().Get("Content-Range"))
	require.Equal(t, "cdef", data.Body.String())

	ack = post(job+"/status", "state=running&phase=verify-nca&written=10&total=20"+
		"&item=base.nca&elapsed=2&rate=5&receive_rate=0&received=4"+
		"&content_done=30&content_total=40&files_done=1&files_total=2&free=0&capacity=4096")
	require.Equal(t, "continue", ack.Body.String())
	current := session.Snapshot().Job
	require.Equal(t, uint64(8), current.SourceSize)
	require.Equal(t, JobProgress{
		Reported: true, Item: "base.nca", Elapsed: 2, Rate: 5, Received: 4,
		ContentDone: 30, ContentTotal: 40, FilesDone: 1, FilesTotal: 2, Capacity: 4096,
	}, current.Progress)

	session.Cancel()
	ack = post(job+"/status", "state=running&phase=write-nca&written=3&total=8")
	require.Equal(t, "cancel", ack.Body.String())
	require.Equal(t, uint64(3), session.Snapshot().Job.Written)
	require.Equal(t, 200, post(job+"/status", "state=canceled").Code)
	require.Equal(t, 404, get(job+"/package", ranges).Code)
	require.NoError(t, session.Install(pkg+".00", "nand"))
	require.Equal(t, 200, post(job+"/status", "state=canceled").Code, "result replay after the next install")
	require.Equal(t, "install 2 nand\ntest.nsz", get(base+"/poll", nil).Body.String())
	require.False(t, session.Snapshot().Job.Progress.Reported, "new installs start with an empty progress report")
	timings := "Install timings (Internal storage): total 10.125s, fetch 5.250s, Zstd 0.500s, AES-CTR 0.125s, write 3.125s, SHA-256 0.625s, other 0.500s"
	diagnostic := "NCAs written 1, reused 0, metadata 1 | " + timings
	require.Equal(t, 200, post(base+"/jobs/2/status", "state=complete&phase=commit&diagnostic="+url.QueryEscape(diagnostic)).Code)
	require.Equal(t, "catalog 2", get(base+"/poll", nil).Body.String())
	require.Contains(t, session.Snapshot().Diagnostics, "Install complete commit")
	require.Contains(t, session.Snapshot().Diagnostics, diagnostic)
	require.NotContains(t, session.Snapshot().Diagnostics, session.pairCode)
}

func TestLargePackageByteRangeAndChangeDetection(t *testing.T) {
	session, mux, err := newSession()
	require.NoError(t, err)
	defer session.Close()
	f, err := os.Create(filepath.Join(t.TempDir(), "test.xcz"))
	require.NoError(t, err)
	const offset = int64(1<<32 + 128)
	_, err = f.WriteAt([]byte("data"), offset)
	require.NoError(t, err)
	require.NoError(t, f.Close())

	session.peer = "192.0.2.1"
	session.token = "test"
	request := func(path, byteRange string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/v1/session/test/"+path, nil)
		if byteRange != "" {
			req.Header.Set("Range", byteRange)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w
	}
	require.Equal(t, 204, request("poll", "").Code)
	require.NoError(t, session.Install(f.Name(), "sd"))
	require.Equal(t, 200, request("poll", "").Code)
	session.job.State = "running"
	rng := fmt.Sprintf("bytes=%d-%d", offset, offset+3)
	const path = "jobs/1/package"
	data := request(path, rng)
	require.Equal(t, 206, data.Code)
	require.Equal(t, fmt.Sprintf("bytes %d-%d/%d", offset, offset+3, offset+4), data.Header().Get("Content-Range"))
	require.Equal(t, "data", data.Body.String())
	require.NoError(t, os.Truncate(f.Name(), offset))
	require.Equal(t, 412, request(path, rng).Code)
}

func TestArchiveFolderRejectsMissingParts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.nsp")
	require.NoError(t, os.Mkdir(path, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(path, "00"), []byte("first"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(path, "02"), []byte("third"), 0600))
	_, err := OpenPackage(path)
	require.ErrorContains(t, err, "missing part 01")
}

func TestFirmwareApprovalIsScopedToInstallAndVersion(t *testing.T) {
	s, request := catalogActionSession(t, "&firmware=23.5.0")
	path := filepath.Join(t.TempDir(), "update.nsp")
	require.NoError(t, os.WriteFile(path, []byte("test"), 0600))
	reply := func(id int, version string) string {
		return request("POST", fmt.Sprintf("/jobs/%d/status", id), "state=running&phase=firmware&item="+version).Body.String()
	}
	require.NoError(t, s.InstallWithFirmwareConfirmation(path, "sd", "23.6.0"))
	request("GET", "/poll", "")
	require.Equal(t, "firmware-approved", reply(1, "23.6.0"))
	require.Empty(t, s.Snapshot().Job.PendingFirmware)
	require.Equal(t, "wait", reply(1, "23.7.0"))
	s.AnswerFirmwareWarning(1, "23.6.0", true)
	require.Equal(t, "wait", reply(1, "23.7.0"))
	s.AnswerFirmwareWarning(1, "23.7.0", true)
	require.Equal(t, "firmware-approved", reply(1, "23.7.0"))
	require.Equal(t, "continue", request("POST", "/jobs/1/status", "state=complete&phase=commit").Body.String())
	require.NoError(t, s.Install(path, "nand"))
	request("GET", "/poll", "")
	require.Equal(t, "wait", reply(2, "23.7.0"))
	s.AnswerFirmwareWarning(1, "23.7.0", true)
	require.Equal(t, "23.7.0", s.Snapshot().Job.PendingFirmware)
	s.AnswerFirmwareWarning(2, "23.7.0", false)
	require.Equal(t, "cancel", reply(2, "23.7.0"))
	require.Empty(t, s.Snapshot().Job.PendingFirmware)
}
