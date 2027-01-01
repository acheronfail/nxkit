package gui

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fyne.io/fyne/v2/widget"
	"github.com/stretchr/testify/require"
)

type payloadTransport func(string) string

func (f payloadTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(f(req.URL.String())))}, nil
}

func TestPayloadReleases(t *testing.T) {
	for _, tc := range []struct {
		source            payloadSource
		tag, asset, local string
	}{
		{payloadSources[0], "v6.5.6", "hekate_ctcaer_6.5.6.bin", "hekate_ctcaer_6.5.6.bin"},
		{payloadSources[1], "1.12.3", "fusee.bin", "fusee_1.12.3.bin"},
		{payloadSources[2], "4.2.0", "TegraExplorer.bin", "TegraExplorer_4.2.0.bin"},
	} {
		t.Run(tc.source.name, func(t *testing.T) {
			dir := t.TempDir()
			const data = "fixture"
			downloads := 0
			client := &http.Client{Transport: payloadTransport(func(url string) string {
				if url == "https://api.github.com/repos/"+tc.source.repo+"/releases/latest" {
					return fmt.Sprintf(`{"tag_name":%q,"assets":[{"name":"hekate_ctcaer_6.5.6__ram8GB.bin"},{"name":%q,"size":7,"digest":"sha256:%x"}]}`, tc.tag, tc.asset, sha256.Sum256([]byte(data)))
				}
				require.Equal(t, "https://github.com/"+tc.source.repo+"/releases/download/"+tc.tag+"/"+tc.asset, url)
				downloads++
				return data
			})}
			release, err := tc.source.latest(t.Context(), client)
			require.NoError(t, err)
			require.Equal(t, tc.local, release.filename)
			require.NoError(t, release.download(t.Context(), client, dir))
			path := filepath.Join(dir, tc.local)
			got, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, data, string(got))
			require.NoError(t, os.WriteFile(path, []byte("local"), 0644))
			require.NoError(t, release.download(t.Context(), client, dir))
			require.Equal(t, 1, downloads)
			got, err = os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, "local", string(got))
		})
	}
}

func TestPayloadRejectsBadDownloads(t *testing.T) {
	dir := t.TempDir()
	client := &http.Client{Transport: payloadTransport(func(string) string { return "fixture" })}
	r := payloadRelease{filename: "test.bin", url: "https://github.com/test", size: 7, digest: "sha256:bad"}
	require.ErrorContains(t, r.download(t.Context(), client, dir), "checksum")
	r.digest = ""
	for _, size := range []int64{6, 8} {
		r.size = size
		require.Error(t, r.download(t.Context(), client, dir))
	}
	require.NoFileExists(t, filepath.Join(dir, r.filename))
}

func TestPayloadDownloadRowTracksLocalVersions(t *testing.T) {
	useTabTestApp(t)
	state.PayloadDirectory = t.TempDir()
	row := payloadDownloadRow{source: payloadSources[1], status: widget.NewLabel(""), action: widget.NewButton("Download", nil)}
	files := []string{filepath.Join(state.PayloadDirectory, "fusee_1.2.3.bin"), "other_1.2.4.bin"}
	row.render(files)
	require.Contains(t, row.status.Text, "In folder: 1.2.3")
	require.NotContains(t, row.status.Text, "1.2.4")
	row.release = payloadRelease{version: "1.2.3", filename: "fusee_1.2.3.bin"}
	row.render(files)
	require.True(t, row.action.Disabled())
	row.render(nil)
	require.False(t, row.action.Disabled())
}

func TestPayloadUpdateUsesNewestLocalVersion(t *testing.T) {
	useTabTestApp(t)
	state.PayloadDirectory = t.TempDir()
	row := payloadDownloadRow{source: payloadSources[1], status: widget.NewLabel(""), action: widget.NewButton("", nil)}
	row.release = payloadRelease{version: "1.11.0", filename: "fusee_1.11.0.bin"}
	files := []string{"fusee_1.10.0.bin", "fusee_1.9.0.bin", "fusee_1.20.0.copy_1.bin"}
	row.render(files)
	require.Equal(t, "Update", row.action.Text)
	require.Equal(t, "v1.10.0 → v1.11.0", row.status.Text)
	row.render(append(files, "fusee_1.12.0.bin"))
	require.Equal(t, "Download", row.action.Text)
	row.render(append(files, filepath.Join(state.PayloadDirectory, row.release.filename)))
	require.Equal(t, "Current", row.action.Text)
	require.True(t, row.action.Disabled())
}
