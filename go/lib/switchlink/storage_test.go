package switchlink

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCompanionStorageInspectionAndFolderListing(t *testing.T) {
	s, mux, err := newSession()
	require.NoError(t, err)
	t.Cleanup(s.Close)
	request := func(method, endpoint, body, byteRange string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, endpoint, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if byteRange != "" {
			req.Header.Set("Range", byteRange)
		}
		result := httptest.NewRecorder()
		mux.ServeHTTP(result, req)
		return result
	}
	base := "/v1/session/" + s.token
	require.Equal(t, http.StatusNotFound, request("POST", base+"/storage", "sd=1&sd_capacity=2", "").Code)
	require.Equal(t, http.StatusOK, request("POST", "/v1/pair/"+s.pairCode, "protocol=1&storage=1", "").Code)
	require.Equal(t, http.StatusNoContent, request("POST", base+"/storage", "sd=0&sd_capacity=20&nand=40&nand_capacity=60", "").Code)
	require.Equal(t, StorageInfo{SD: Space{Capacity: 20}, Internal: Space{Free: 40, Capacity: 60}}, s.Snapshot().Storage)

	require.Error(t, s.BrowseFolders("../Nintendo"))
	require.NoError(t, s.BrowseFolders("switch/save files"))
	require.Equal(t, "folders 1\nswitch/save files", request("GET", base+"/poll", "", "").Body.String())
	require.NoError(t, s.BrowseFolders("switch"))
	require.Equal(t, http.StatusNoContent, request("POST", base+"/folders/1", "ok\nold\n", "").Code)
	require.True(t, s.Snapshot().Folders.Pending)
	require.Equal(t, http.StatusNoContent, request("POST", base+"/folders/2", "ok\nbackups\n.zips\nbackups\n..\nother/path\n", "").Code)
	require.Equal(t, FolderListing{Revision: 2, Path: "switch", Names: []string{".zips", "backups"}}, s.Snapshot().Folders)

	file := filepath.Join(t.TempDir(), "example.nsz")
	require.NoError(t, os.WriteFile(file, []byte("01234567"), 0o600))
	require.NoError(t, s.InspectPackage(file))
	require.Equal(t, "inspect 1", request("GET", base+"/poll", "", "").Body.String())
	require.NoError(t, s.InspectPackage(file))
	require.Equal(t, http.StatusNotFound, request("GET", base+"/inspect/1/package", "", "bytes=1-3").Code)
	reply := request("GET", base+"/inspect/2/package", "", "bytes=1-3")
	require.Equal(t, http.StatusPartialContent, reply.Code)
	require.Equal(t, "123", reply.Body.String())
	require.Equal(t, http.StatusNoContent, request("POST", base+"/inspect/2", "sd_min=8&sd_max=24&nand_min=0&nand_max=0", "").Code)
	require.Equal(t, PackageInspection{Revision: 2, SD: SpaceEstimate{Minimum: 8, Maximum: 24, Known: true},
		Internal: SpaceEstimate{Known: true}}, s.Snapshot().Inspection)
}
