package switchlink

import (
	"bytes"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const fixtureTitle = "0100000000000000"

const fixtureCatalog = "title\t" + fixtureTitle + "\tTest title\t1.2\n" +
	"content\t" + fixtureTitle + "\t0\tBase\tSD card\n"

func catalogActionSession(t *testing.T, capabilities string) (*Session, func(string, string, string) *httptest.ResponseRecorder) {
	t.Helper()
	s, mux, err := newSession()
	require.NoError(t, err)
	t.Cleanup(s.Close)
	roundTrip := func(method, url, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, url, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		reply := httptest.NewRecorder()
		mux.ServeHTTP(reply, req)
		return reply
	}
	require.Equal(t, http.StatusOK, roundTrip("POST", "/v1/pair/"+s.pairCode, "protocol=1"+capabilities).Code)
	request := func(method, path, body string) *httptest.ResponseRecorder {
		return roundTrip(method, "/v1/session/"+s.token+path, body)
	}
	require.Equal(t, http.StatusNoContent, request("POST", "/catalog/1", fixtureCatalog).Code)
	return s, request
}

func TestTitleArtworkIsLazyAndBoundToTheCatalog(t *testing.T) {
	s, request := catalogActionSession(t, "&artwork=1")
	require.Equal(t, http.StatusNoContent, request("GET", "/poll", "").Code)
	require.Nil(t, s.TitleIcon(1, fixtureTitle))
	require.Equal(t, "artwork 1 "+fixtureTitle, request("GET", "/poll", "").Body.String())
	var jpegData bytes.Buffer
	bitmap := image.NewRGBA(image.Rect(0, 0, 16, 16))
	require.NoError(t, jpeg.Encode(&jpegData, bitmap, nil))
	before := s.Snapshot().ArtworkRevision
	require.Equal(t, http.StatusNoContent, request("POST", "/artwork/1/"+fixtureTitle, jpegData.String()).Code)
	require.Equal(t, before+1, s.Snapshot().ArtworkRevision)
	require.Equal(t, bitmap.Bounds(), s.TitleIcon(1, fixtureTitle).Bounds())
	require.Equal(t, http.StatusNoContent, request("GET", "/poll", "").Code)

	s.RefreshCatalog()
	require.Equal(t, http.StatusNoContent, request("POST", "/catalog/2", fixtureCatalog).Code)
	require.Nil(t, s.TitleIcon(2, fixtureTitle))
	require.Equal(t, http.StatusNoContent, request("POST", "/artwork/1/"+fixtureTitle, jpegData.String()).Code)
	require.Equal(t, "artwork 2 "+fixtureTitle, request("GET", "/poll", "").Body.String())
	require.Equal(t, http.StatusNoContent, request("POST", "/artwork/2/"+fixtureTitle, "bad jpeg").Code)
	require.Nil(t, s.TitleIcon(2, fixtureTitle))
	require.Equal(t, http.StatusNoContent, request("GET", "/poll", "").Code)
}

func TestTitleDeletionRequiresCurrentCatalogAndRefreshesOnResult(t *testing.T) {
	old, oldRequest := catalogActionSession(t, "")
	require.Error(t, old.DeleteTitle(1, fixtureTitle))
	require.Nil(t, old.TitleIcon(1, fixtureTitle))
	require.Equal(t, http.StatusNoContent, oldRequest("GET", "/poll", "").Code)

	s, request := catalogActionSession(t, "&deletion=1")
	require.Error(t, s.DeleteTitle(0, fixtureTitle))
	require.Error(t, s.DeleteTitle(1, "0100000000000800"))
	s.RefreshCatalog()
	require.Error(t, s.DeleteTitle(1, fixtureTitle))
	require.Equal(t, "catalog 2", request("GET", "/poll", "").Body.String())
	require.Equal(t, http.StatusNoContent, request("POST", "/catalog/2", fixtureCatalog).Code)
	require.NoError(t, s.DeleteTitle(2, fixtureTitle))
	require.Error(t, s.DeleteTitle(2, fixtureTitle))
	require.Equal(t, "delete 1 2 "+fixtureTitle, request("GET", "/poll", "").Body.String())
	require.Equal(t, http.StatusNotFound, request("GET", "/jobs/1/package", "").Code)
	s.Cancel()
	require.False(t, s.Snapshot().Job.Canceling)

	for range 2 {
		require.Equal(t, "continue", request("POST", "/jobs/1/status", "state=complete&phase=delete").Body.String())
	}
	require.Equal(t, "complete", s.Snapshot().Job.State)
	require.Equal(t, "catalog 3", request("GET", "/poll", "").Body.String())
	require.Equal(t, http.StatusNoContent, request("POST", "/catalog/3", "").Code)
	require.Empty(t, s.Snapshot().Titles)
	require.Error(t, s.DeleteTitle(3, fixtureTitle))
}
