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

func TestRollbackTargetsOnlyHighestUpdate(t *testing.T) {
	const app = "010013c00e930000"
	base := Content{app, 0, "Base", "Internal"}
	latest := Content{"010013c00e930800", 851968, "Update", "SD card"}
	previous := Content{latest.ID, 655360, "Update", "Internal"}
	older := Content{latest.ID, 131072, "Update", "SD card"}
	dlc := Content{"010013c00e931001", 1000000, "DLC", "Internal"}
	title := Title{ID: app, Contents: []Content{older, base, latest, previous, dlc}}
	plan, ok := title.RollbackPlan()
	require.True(t, ok)
	require.Equal(t, UpdateRollback{latest, previous}, plan)
	title.Contents = []Content{latest, base, dlc}
	plan, ok = title.RollbackPlan()
	require.True(t, ok)
	require.Equal(t, UpdateRollback{latest, base}, plan)
	for _, contents := range [][]Content{
		{base, dlc}, {latest}, {base, base, latest}, {base, latest, latest},
		{base, latest, {latest.ID, latest.Version, "Update", "Internal"}},
		{base, {app, 851968, "Update", "SD card"}}, {base, {latest.ID, 851968, "Update", "System"}},
	} {
		title.Contents = contents
		_, ok := title.RollbackPlan()
		require.False(t, ok)
	}
}

func TestRollbackProtocol(t *testing.T) {
	const catalog = fixtureCatalog + "content\t0100000000000800\t851968\tUpdate\tSD card\ncontent\t0100000000000800\t655360\tUpdate\tInternal\n"
	for _, outcome := range []string{"complete", "partial", "failed"} {
		s, request := catalogActionSession(t, "&rollback=1")
		s.RefreshCatalog()
		require.Equal(t, 204, request("POST", "/catalog/2", catalog).Code)
		plan, ok := s.Snapshot().Titles[0].RollbackPlan()
		require.True(t, ok)
		old, _ := catalogActionSession(t, "&deletion=1")
		require.Error(t, old.RollbackUpdate(1, fixtureTitle, plan))
		require.Error(t, s.RollbackUpdate(1, fixtureTitle, plan))
		require.Error(t, s.RollbackUpdate(2, fixtureTitle, UpdateRollback{plan.Keep, plan.Remove}))
		require.NoError(t, s.RollbackUpdate(2, fixtureTitle, plan))
		require.Error(t, s.RollbackUpdate(2, fixtureTitle, plan))
		require.Equal(t, "rollback 1 2 "+fixtureTitle+"\n851968 SD card 655360 Internal Update", request("GET", "/poll", "").Body.String())
		s.Cancel()
		require.False(t, s.Snapshot().Job.Canceling)
		require.Equal(t, "continue", request("POST", "/jobs/1/status", "state="+outcome+"&phase=rollback").Body.String())
		require.Equal(t, "catalog 3", request("GET", "/poll", "").Body.String())
		require.Error(t, s.RollbackUpdate(2, fixtureTitle, plan))
	}
}

func TestLaunchWarningRequiresExplicitJobSpecificChoice(t *testing.T) {
	const catalog = fixtureCatalog + "content\t0100000000000800\t851968\tUpdate\tSD card\n"
	const code = "0x00015810"
	for _, reply := range []string{"restore-update", "remove-update"} {
		s, request := catalogActionSession(t, "&rollback=1&launchreset=1")
		s.RefreshCatalog()
		require.Equal(t, 204, request("POST", "/catalog/2", catalog).Code)
		plan, ok := s.Snapshot().Titles[0].RollbackPlan()
		require.True(t, ok)
		require.NoError(t, s.RollbackUpdate(2, fixtureTitle, plan))
		require.Contains(t, request("GET", "/poll", "").Body.String(), "rollback 1 ")
		warn := func(value string) string {
			return request("POST", "/jobs/1/status", "state=running&phase=launch-warning&message="+value).Body.String()
		}
		require.Equal(t, "wait", warn(code))
		require.Equal(t, code, s.Snapshot().Job.LaunchWarning)
		require.Equal(t, plan, s.Snapshot().Job.Versions)
		s.AnswerLaunchWarning(2, code, true)
		s.AnswerLaunchWarning(1, "0x00000001", true)
		require.Equal(t, "wait", warn(code))
		s.AnswerLaunchWarning(1, code, reply == "remove-update")
		s.AnswerLaunchWarning(1, code, reply != "remove-update")
		for range 2 {
			require.Equal(t, reply, warn(code))
			require.Empty(t, s.Snapshot().Job.LaunchWarning)
		}
		require.Equal(t, "restore-update", warn("0x00000002"))
		require.Equal(t, "restore-update", warn("bad"))
		require.Equal(t, "continue", request("POST", "/jobs/1/status", "state=canceled&phase=rollback&message=Update+restored").Body.String())
		require.Contains(t, s.Snapshot().Diagnostics, "Update restored")
		require.Equal(t, "continue", warn(code))
		require.Empty(t, s.Snapshot().Job.LaunchWarning)
		require.Equal(t, "catalog 3", request("GET", "/poll", "").Body.String())
	}
}

func TestResetRequiredVersionUsesInstalledContentOnly(t *testing.T) {
	old, _ := catalogActionSession(t, "&rollback=1")
	base := Content{fixtureTitle, 0, "Base", "SD card"}
	require.Error(t, old.ResetRequiredVersion(1, fixtureTitle, base))
	s, request := catalogActionSession(t, "&launchreset=1")
	current, ok := s.Snapshot().Titles[0].InstalledVersion()
	require.True(t, ok)
	require.Equal(t, base, current)
	require.Error(t, s.ResetRequiredVersion(0, fixtureTitle, base))
	require.NoError(t, s.ResetRequiredVersion(1, fixtureTitle, base))
	require.Equal(t, "reset-version 1 1 "+fixtureTitle+"\n0 SD card Base", request("GET", "/poll", "").Body.String())
	s.Cancel()
	require.False(t, s.Snapshot().Job.Canceling)
	require.Error(t, s.ResetRequiredVersion(1, fixtureTitle, base))
	require.Equal(t, "continue", request("POST", "/jobs/1/status", "state=complete&phase=reset-version&diagnostic=launch+previous=v851968+requested=v0+resulting=v0").Body.String())
	require.Contains(t, s.Snapshot().Diagnostics, "launch previous=v851968 requested=v0 resulting=v0")
	require.Error(t, s.ResetRequiredVersion(1, fixtureTitle, base))
	const catalog = fixtureCatalog + "content\t0100000000000800\t851968\tUpdate\tInternal\ncontent\t0100000000001001\t900000\tDLC\tSD card\n"
	require.Equal(t, 204, request("POST", "/catalog/2", catalog).Code)
	require.Error(t, s.ResetRequiredVersion(2, fixtureTitle, base))
	current, ok = s.Snapshot().Titles[0].InstalledVersion()
	require.True(t, ok)
	require.Equal(t, uint32(851968), current.Version)
	require.NoError(t, s.ResetRequiredVersion(2, fixtureTitle, current))
	require.Equal(t, "reset-version 2 2 "+fixtureTitle+"\n851968 Internal Update", request("GET", "/poll", "").Body.String())
}
