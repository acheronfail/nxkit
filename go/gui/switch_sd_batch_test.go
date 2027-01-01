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
	"time"

	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
	"github.com/acheronfail/nxkit/lib/switchlink"
	"github.com/stretchr/testify/require"
)

// Exercise the real request and job handlers with a simulated Companion.
func TestSDTransfersAgainstCompanion(t *testing.T) {
	useTabTestApp(t)
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "AppData"} {
		t.Setenv(key, t.TempDir())
	}
	session, err := switchlink.Start("127.0.0.1")
	require.NoError(t, err)
	t.Cleanup(session.Close)
	tools, _, _, pane := newSwitchTools(defaultToolsTabDependencies())
	tools.session = session
	tools.stop = make(chan struct{})
	base := "http://" + session.Snapshot().Address + "/v1/"
	client := http.Client{Timeout: 3 * time.Second}
	request := func(path, body string) string {
		method := "POST"
		if body == "" {
			method = "GET"
		}
		req, err := http.NewRequest(method, base+path, strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		res, err := client.Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		require.Less(t, res.StatusCode, 300)
		raw, err := io.ReadAll(res.Body)
		require.NoError(t, err)
		return string(raw)
	}

	pair := request("wifi/pair", "protocol=1&pin="+session.Snapshot().PairCode+"&sdfiles=1&sdmanage=1&filecopy=1&filereplace=1")
	base += "session/" + strings.Split(pair, "\n")[0] + "/"
	require.Equal(t, "catalog 1", request("poll", ""))
	tools.update()
	require.Equal(t, "sd-list2 1\nswitch", request("poll", ""))
	request("folders/1", "ok\nd\t0\t0\tapps\nf\t1\t0\ta.txt\n")
	tools.update()
	parent := t.TempDir()
	var msg string
	report := func(v string) { msg = v }
	tools.downloadBatch(parent, 1, []browserEntry{{name: "apps", dir: true}, {name: "a.txt"}}, report)
	send := func(id int, name, data string) {
		require.Equal(t, fmt.Sprintf("sd-download %d\nswitch/%s", id, name), request("poll", ""))
		job := fmt.Sprintf("jobs/%d/", id)
		request(job+"status", "state=running&phase=sd-download")
		request(job+"file/0", data)
		request(job+"status", fmt.Sprintf("state=complete&written=%d&file_hash=%x", len(data), sha256.Sum256([]byte(data))))
		tools.update()
	}
	send(1, "a.txt", "a")
	require.Equal(t, "sd-list2 2\nswitch/apps", request("poll", ""))
	request("folders/2", "ok\nd\t0\t0\tempty\nf\t1\t1000\tb.txt\n")
	tools.update()
	send(2, "apps/b.txt", "b")
	require.Equal(t, "sd-list2 3\nswitch/apps/empty", request("poll", ""))
	request("folders/3", "ok\n")
	tools.update()
	require.Nil(t, tools.batch)
	require.Contains(t, msg, "Copy complete")
	require.Equal(t, "sd-list2 4\nswitch", request("poll", ""))
	roots, err := os.ReadDir(parent)
	require.NoError(t, err)
	require.Len(t, roots, 1)
	root := filepath.Join(parent, roots[0].Name())
	require.DirExists(t, filepath.Join(root, "apps", "empty"))
	for name, data := range map[string]string{"apps/b.txt": "b", "a.txt": "a"} {
		got, err := os.ReadFile(filepath.Join(root, name))
		require.NoError(t, err)
		require.Equal(t, data, string(got))
	}
	request("folders/4", "ok\nd\t0\t0\tapps\n")
	tools.update()
	tools.downloadBatch(parent, 4, []browserEntry{{name: "apps", dir: true}}, report)
	request("folders/5", "error\nCannot read this folder")
	tools.update()
	require.Nil(t, tools.batch)
	require.Contains(t, msg, "Cannot read")
	require.Equal(t, "sd-list2 6\nswitch", request("poll", ""))

	request("folders/6", "ok\nf\t12\t0\tA.txt\n")
	tools.update()
	w := test.NewTempWindow(t, pane.region)
	previous := mainWindow
	mainWindow = w
	t.Cleanup(func() { mainWindow = previous })
	tools.uploadSD([]string{filepath.Join(root, "a.txt")}, "switch", false, false, report, report)
	popup := w.Canvas().Overlays().Top().(*widget.PopUp)
	test.Tap(findButtonByText(t, popup.Content, "Keep both"))
	require.Equal(t, "copy 3 1\nswitch/a (2).txt", request("poll", ""))
}

func TestPlanSDUploads(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "a.txt")
	require.NoError(t, os.WriteFile(file, nil, 0600))
	existing := []switchlink.SDEntry{{Name: "A.txt"}, {Name: "a (2).txt"}, {Name: filepath.Base(dir), IsFolder: true}}
	items, n, replace, err := planSDUploads([]string{file}, existing)
	require.NoError(t, err)
	require.True(t, replace)
	require.Equal(t, 1, n)
	require.Equal(t, "a (3).txt", items[0].alternative)
	items, n, replace, err = planSDUploads([]string{file, file, dir}, existing)
	require.NoError(t, err)
	require.Equal(t, 3, n)
	require.False(t, replace)
	require.Equal(t, "a (4).txt", items[1].alternative)
}
