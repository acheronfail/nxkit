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

	"github.com/stretchr/testify/require"
)

func TestSDFileOperations(t *testing.T) {
	s, mux, err := newSession()
	require.NoError(t, err)
	t.Cleanup(s.Close)
	request := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	base := "/v1/session/" + s.token
	poll := func() string { return request(http.MethodGet, base+"/poll", "").Body.String() }
	post := func(path, body string) *httptest.ResponseRecorder {
		return request(http.MethodPost, base+path, body)
	}
	require.Equal(t, http.StatusOK, request(http.MethodPost, "/v1/pair/"+s.pairCode, "protocol=1&sdfiles=1").Code)
	require.Equal(t, "catalog 1", poll())
	require.NoError(t, s.BrowseFolders("switch/My files"))
	require.Equal(t, "sd-list 1\nswitch/My files", poll())

	const listing = "ok\nf\tbé.txt\nd\tapps\nf\ta.txt\nf\tbé.txt\nf\t..\nf\tone/two\n"
	require.Equal(t, http.StatusNoContent, post("/folders/1", listing).Code)
	require.Equal(t, []SDEntry{{Name: "apps", IsFolder: true}, {Name: "a.txt"}, {Name: "bé.txt"}}, s.Snapshot().Folders.Entries)
	require.ErrorContains(t, s.DeleteSDFile(1, "apps"), "select a file")

	dir := t.TempDir()
	destination := filepath.Join(dir, "download.txt")
	require.NoError(t, os.WriteFile(destination, []byte("original"), 0600))
	checkLocal := func(want string) {
		t.Helper()
		got, err := os.ReadFile(destination)
		require.NoError(t, err)
		require.Equal(t, want, string(got))
		files, err := os.ReadDir(dir)
		require.NoError(t, err)
		require.Len(t, files, 1)
	}
	complete := func(content string) string {
		return fmt.Sprintf("state=complete&written=%d&file_hash=%x", len(content), sha256.Sum256([]byte(content)))
	}
	const running = "state=running&phase=sd-download"

	require.NoError(t, s.DownloadSDFile(1, "bé.txt", destination))
	require.Equal(t, "sd-download 1\nswitch/My files/bé.txt", poll())
	require.Equal(t, http.StatusOK, post("/jobs/1/status", running).Code)
	require.Equal(t, http.StatusNotFound, post("/jobs/1/backup/0", "wrong route").Code)
	require.Equal(t, http.StatusConflict, post("/jobs/1/file/1", "wrong offset").Code)
	require.Equal(t, http.StatusNoContent, post("/jobs/1/file/0", "new").Code)
	require.Equal(t, http.StatusNoContent, post("/jobs/1/file/3", " data").Code)
	require.Equal(t, "download-failed", post("/jobs/1/status", complete("bad data")).Body.String())
	checkLocal("original")

	require.NoError(t, s.DownloadSDFile(1, "bé.txt", destination))
	require.Equal(t, "sd-download 2\nswitch/My files/bé.txt", poll())
	require.Equal(t, http.StatusOK, post("/jobs/2/status", running).Code)
	require.Equal(t, http.StatusNoContent, post("/jobs/2/file/0", "new").Code)
	s.Cancel()
	require.Equal(t, http.StatusConflict, post("/jobs/2/file/3", " data").Code)
	require.Equal(t, "download-canceled", post("/jobs/2/status", complete("new")).Body.String())
	checkLocal("original")

	for id, content := range []string{"new data", ""} {
		jobURL := fmt.Sprintf("/jobs/%d", id+3)
		require.NoError(t, s.DownloadSDFile(1, "bé.txt", destination))
		require.True(t, strings.HasPrefix(poll(), "sd-download "))
		require.Equal(t, http.StatusOK, post(jobURL+"/status", running).Code)
		if content != "" {
			require.Equal(t, http.StatusNoContent, post(jobURL+"/file/0", content[:3]).Code)
			require.Equal(t, http.StatusNoContent, post(jobURL+"/file/3", content[3:]).Code)
		}
		require.Equal(t, "continue", post(jobURL+"/status", complete(content)).Body.String())
		require.Equal(t, "complete", s.Snapshot().Job.State)
		checkLocal(content)
	}

	require.NoError(t, s.DeleteSDFile(1, "a.txt"))
	require.Equal(t, "sd-delete 5\nswitch/My files/a.txt", poll())
	s.Cancel()
	require.False(t, s.Snapshot().Job.Canceling)
	require.Equal(t, "continue", post("/jobs/5/status", "state=running&phase=sd-delete").Body.String())
	require.Equal(t, "continue", post("/jobs/5/status", "state=complete").Body.String())
	require.Equal(t, "sd-list 2\nswitch/My files", poll())
	require.ErrorContains(t, s.DeleteSDFile(1, "a.txt"), "refresh")
	require.Equal(t, http.StatusNoContent, post("/folders/2", "ok\nd\tapps\nf\tbé.txt\n").Code)
	require.ErrorContains(t, s.DeleteSDFile(2, "a.txt"), "select a file")
}

func TestSDManagement(t *testing.T) {
	s, mux, err := newSession()
	require.NoError(t, err)
	t.Cleanup(s.Close)
	request := func(method, path, body string) string {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		require.Less(t, w.Code, 300)
		return w.Body.String()
	}
	base := "/v1/session/" + s.token
	poll := func() string { return request("GET", base+"/poll", "") }
	post := func(path, body string) { request("POST", base+path, body) }
	request("POST", "/v1/pair/"+s.pairCode, "protocol=1&sdfiles=1&sdmanage=1")
	require.Equal(t, "catalog 1", poll())
	require.NoError(t, s.BrowseFolders("switch"))
	const listing = "ok\nd\t0\t0\tapps\nf\t512\t12345\tsettings.ini\n"
	require.Equal(t, "sd-list2 1\nswitch", poll())
	post("/folders/1", listing)
	require.Equal(t, SDEntry{Name: "settings.ini", Size: 512, Modified: 12345}, s.Snapshot().Folders.Entries[1])
	require.Error(t, s.MoveSDEntry(1, "apps", "switch/APPS/sub"))
	require.Error(t, s.CreateSDFolder(1, "../invalid"))
	require.Error(t, s.RenameSDEntry(1, "apps", "SETTINGS.ini"))
	require.Error(t, s.RenameSDEntry(1, "missing", "new"))
	require.NoError(t, s.CreateSDFolder(1, "New folder"))
	require.Equal(t, "sd-edit 1\n\nswitch/New folder", poll())
	post("/jobs/1/status", "state=complete")
	require.Equal(t, "sd-list2 2\nswitch", poll())
	post("/folders/2", listing)
	require.Error(t, s.MoveSDEntry(1, "apps", ""))
	require.NoError(t, s.MoveSDEntry(2, "apps", ""))
	require.Equal(t, "sd-edit 2\nswitch/apps\napps", poll())
	post("/jobs/2/status", "state=complete")
	post("/folders/3", listing)
	require.NoError(t, s.RenameSDEntry(3, "settings.ini", "new.ini"))
	require.Equal(t, "sd-edit 3\nswitch/settings.ini\nswitch/new.ini", poll())
	post("/jobs/3/status", "state=complete")
	post("/folders/4", "ok\nf\twrong\t0\tfile\n")
	require.NotEmpty(t, s.Snapshot().Folders.Error)
}
