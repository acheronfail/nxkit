package gui

import (
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/storage"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
	"github.com/acheronfail/nxkit/lib/pfs0"
	"github.com/acheronfail/nxkit/lib/switchlink"
	"github.com/stretchr/testify/require"
)

func TestCompanionVersionsAndDiscovery(t *testing.T) {
	useTabTestApp(t)
	old := companionNRO
	t.Cleanup(func() { companionNRO = old })
	metadata := make([]byte, 0x4000)
	copy(metadata[0x3060:], "1.23")
	data, err := os.ReadFile(writeNROFixture(t, nil, metadata, nil))
	require.NoError(t, err)
	companionNRO = data
	require.Equal(t, "1.23", companionDisplayVersion(companionNRO))
	require.Empty(t, companionDisplayVersion(companionNRO[:96]))
	require.True(t, newerCompanion("1.23", "1.9"))
	require.False(t, newerCompanion("1.23", "1.23"))
	require.False(t, newerCompanion("1.2", "1.23"))
	require.False(t, newerCompanion("1.23", "unknown"))
	deps := defaultToolsTabDependencies()
	tools, _, _, _ := newSwitchTools(deps)
	connection := tools.connection(deps, nil)
	s := switchlink.Snapshot{Connected: true, Paired: true, Transport: "USB", Device: switchlink.Device{Version: "1.22", FileCopy: true}}
	render := func() {
		tools.snapshot = s
		for _, r := range tools.render {
			r(s)
		}
	}
	render()
	require.False(t, findVisibleButtonByText(t, connection, "Update companion").Disabled())
	requireTabLabelContaining(t, connection, "1.23 available")
	s.Job = switchlink.Job{ID: 1, Action: "update", State: "running", Written: 1, Total: 2}
	render()
	require.True(t, findVisibleButtonByText(t, connection, "Update companion").Disabled())
	requireTabLabelContaining(t, connection, "Updating Companion… 50%")
	s.Job.State = "complete"
	render()
	requireTabLabelContaining(t, connection, "Close and reopen")
	require.Zero(t, visibleButtonCountByText(connection, "Update companion"))
	s.Job = switchlink.Job{}
	s.Device.Version = "1.23"
	render()
	require.Zero(t, visibleButtonCountByText(connection, "Update companion"))
	test.Tap(findVisibleButtonByText(t, connection, "Details"))
	render()
	requireTabLabelContaining(t, connection, "Companion is up to date")
	require.NotNil(t, findVisibleButtonByText(t, connection, "Update companion"))
	s.Device.Version = "1.24"
	render()
	require.Zero(t, visibleButtonCountByText(connection, "Update companion"))
}

func TestInstallQueueDropOrderAndRecovery(t *testing.T) {
	useTabTestApp(t)
	deps := defaultToolsTabDependencies()
	updates := make(chan func(), 10)
	deps.updateUI = func(cb func()) { updates <- cb }
	tools, _, pane, _ := newSwitchTools(deps)
	q := &tools.installs
	w := test.NewTempWindow(t, pane.region)
	w.Resize(fyne.NewSize(640, 540))
	dir := t.TempDir()
	a, b := filepath.Join(dir, "A.nsp"), filepath.Join(dir, "B.nsp")
	for _, path := range []string{a, b} {
		require.NoError(t, os.WriteFile(path, []byte("demo"), 0600))
	}
	pos := fyne.CurrentApp().Driver().AbsolutePositionForObject(pane.region).Add(fyne.NewPos(20, 20))
	handleToolDrop(pos, []fyne.URI{storage.NewFileURI(a), storage.NewFileURI(b), storage.NewFileURI(a)}, []*toolDropTarget{pane.toolDropTarget})
	require.Equal(t, []string{a, b}, q.files)
	requireTabLabelContaining(t, pane.region, "already in the list")
	test.Tap(findVisibleButtonByText(t, pane.region, "Up"))
	require.Equal(t, []string{b, a}, q.files)
	for _, state := range []string{"canceled", "failed", "partial"} {
		q.running = true
		q.finish(switchlink.Job{State: state, Message: "Check storage."})
		require.False(t, q.running)
		require.Contains(t, q.failure, "Check storage.")
		require.Equal(t, []string{b, a}, q.files)
	}
	q.jobID = 3
	q.session = &switchlink.Session{}
	tools.update()
	require.False(t, q.running)
	require.Contains(t, q.failure, "Connection closed")
	require.Equal(t, []string{b, a}, q.files)
	if q.cancel != nil {
		q.cancel()
	}
}

// Exercise the desktop queue against the real protocol on loopback. No
// Companion or writable device is involved.
func TestSequentialInstallChecksEachFileAndPausesOnFirmwareWarning(t *testing.T) {
	useTabTestApp(t)
	dir := t.TempDir()
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "AppData"} {
		t.Setenv(key, dir)
	}
	makeFile := func(name string, version uint32) string {
		d := make([]byte, 0x38)
		d[12], d[14] = 0x81, 0x18
		binary.LittleEndian.PutUint32(d[0x28:], version)
		path := filepath.Join(dir, name)
		_, err := pfs0.Build(path, []pfs0.BuildEntry{{Name: "demo.cnmt", Data: d}})
		require.NoError(t, err)
		return path
	}
	a, b, c := makeFile("A.nsp", 0x58000000), makeFile("B.nsp", 0x5c600000), makeFile("C.nsp", 0x58000000)
	deps := defaultToolsTabDependencies()
	updates := make(chan func(), 10)
	deps.updateUI = func(f func()) { updates <- f }
	deps.choosePackages = func(chosen func([]string)) { chosen([]string{a, b}) }
	tools, _, pane, _ := newSwitchTools(deps)
	w := test.NewTempWindow(t, pane.region)
	prev := mainWindow
	mainWindow = w
	t.Cleanup(func() { mainWindow = prev })
	session, err := switchlink.Start("127.0.0.1")
	require.NoError(t, err)
	t.Cleanup(session.Close)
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
	pair := request("wifi/pair", "protocol=1&pin="+session.Snapshot().PairCode+"&storage=1&filecopy=1&firmware=23.5.0")
	base += "session/" + strings.Split(pair, "\n")[0] + "/"
	require.Equal(t, "catalog 1", request("poll", ""))
	tools.update()
	tap := func(text string) {
		button := findVisibleButtonByText(t, pane.region, text)
		require.False(t, button.Disabled(), text)
		test.Tap(button)
	}
	inspect := func(space int) {
		rev := session.Snapshot().Inspection.Revision
		require.True(t, session.Snapshot().Inspection.Pending)
		require.Equal(t, fmt.Sprintf("inspect %d", rev), request("poll", ""))
		request(fmt.Sprintf("inspect/%d", rev), fmt.Sprintf("sd=%d&sd_capacity=100&sd_min=20&sd_max=20&nand=50&nand_capacity=100&nand_min=20&nand_max=20", space))
		tools.update()
		applyUIUpdate(t, updates)
	}
	test.Tap(findVisibleButtonByText(t, pane.action, "Add files…"))
	inspect(50)
	tap("Install 2 files")
	require.Contains(t, request("poll", ""), "install 1 sd\nA.nsp")
	request("jobs/1/status", "state=running&phase=write-nca&elapsed=1&content_done=1&content_total=2")
	tools.update()
	pane.drop(c)
	requireTabLabel(t, pane.region, "Installing 1 of 3")
	requireTabLabel(t, pane.region, "50%")
	var bars int
	visitTabWidgets(pane.region, func(o fyne.CanvasObject) {
		if _, ok := o.(*widget.ProgressBar); ok {
			bars++
		}
	})
	require.Equal(t, 1, bars)
	request("jobs/1/status", "state=complete&phase=commit")
	tools.update()
	inspect(30)
	popup := w.Canvas().Overlays().Top().(*widget.PopUp)
	test.Tap(findButtonByText(t, popup.Content, "Install anyway"))
	require.Contains(t, request("poll", ""), "install 2 sd\nB.nsp")
	require.Equal(t, "firmware-approved", request("jobs/2/status", "state=running&phase=firmware&item=23.6.0"))
	request("jobs/2/status", "state=complete&phase=commit")
	tools.update()
	inspect(10)
	require.False(t, session.Snapshot().Job.Active())
	require.True(t, findVisibleButtonByText(t, pane.region, "Install").Disabled())
	requireTabLabelContaining(t, pane.region, "Change storage")
	var target *widget.Select
	visitTabWidgets(pane.region, func(o fyne.CanvasObject) {
		if x, ok := o.(*widget.Select); ok && x.Selected == "SD card" {
			target = x
		}
	})
	require.NotNil(t, target)
	target.SetSelected("Internal storage")
	tap("Install")
	require.Contains(t, request("poll", ""), "install 3 nand\nC.nsp")
	request("jobs/3/status", "state=complete&phase=commit")
	tools.update()
	requireTabLabel(t, pane.region, "3 files installed")
	require.Empty(t, tools.installs.files)
	require.Zero(t, visibleButtonCountByText(pane.region, "Install"))
	requireToolProgressHidden(t, pane.region)
	require.Nil(t, pane.job)
}

func TestInstallQueueMetadata(t *testing.T) {
	for _, tc := range []struct{ filename, title, description, art string }{
		{"Tidal Echoes [0100111122220000][v0].nsp", "Tidal Echoes", "Base game · v0  ·  NSP", "0100111122220000"},
		{"Tidal Echoes [0100111122220800][v65536].NSZ.00", "Tidal Echoes", "Update v65536  ·  NSZ", "0100111122220000"},
		{"Untitled.xci", "Untitled.xci", "XCI", ""},
	} {
		name, description, id := installLabels(tc.filename)
		require.Equal(t, tc.title, name)
		require.Equal(t, tc.description, description)
		require.Equal(t, tc.art, id)
	}
}
