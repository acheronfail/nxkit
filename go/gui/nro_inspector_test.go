package gui

import (
	"bytes"
	"encoding/binary"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/storage"
	"fyne.io/fyne/v2/test"
	"github.com/acheronfail/nxkit/lib/nacp"
	"github.com/acheronfail/nxkit/lib/romfs"
	"github.com/acheronfail/nxkit/resources"
	"github.com/stretchr/testify/require"
)

func TestToolsInspectNROAndBrowseRomFS(t *testing.T) {
	useTabTestApp(t)
	fixture := makeInspectableNRO(t)
	original, err := os.ReadFile(fixture)
	require.NoError(t, err)
	broken := filepath.Join(t.TempDir(), "broken.nro")
	writeTabTestFile(t, broken, []byte("not an NRO"))
	destination := filepath.Join(t.TempDir(), "guide.txt")
	choice := broken
	updates := make(chan func(), 1)
	forwarder := newForwarderTab(defaultForwarderDependencies())
	deps := inactiveToolsTabDependencies(t)
	deps.chooseFile = func(title string, filters []nativeFileFilter, chosen func(string)) {
		require.Equal(t, "Choose NRO…", title)
		require.Equal(t, []nativeFileFilter{extensionFilter("Homebrew apps", ".nro")}, filters)
		chosen(choice)
	}
	deps.saveFile = func(_ string, name string, _ []nativeFileFilter, chosen func(string)) {
		require.Equal(t, "guide.txt", name)
		chosen(destination)
	}
	deps.updateUI = func(f func()) { updates <- f }
	deps.useInForwarder = forwarder.useNRO
	window := test.NewTempWindow(t, nil)
	oldWindow := mainWindow
	mainWindow = window
	t.Cleanup(func() {
		mainWindow = oldWindow
		registerWindowDropHandler(windowDropHandlerTools, nil)
		setActiveWindowDropHandler("")
	})
	setActiveWindowDropHandler(windowDropHandlerTools)
	view := newToolsTab(deps)
	tab := view.content
	window.SetContent(tab)
	window.Resize(fyne.NewSize(480, 620))
	tap := func(label string) { test.Tap(findVisibleButtonByText(t, tab, label)) }
	view.tabs.picker.SetSelected("Inspect NRO")
	tap("Choose NRO…")
	applyUIUpdate(t, updates)
	requireTabLabelContaining(t, tab, "Couldn’t inspect the NRO")

	choice = fixture
	tap("Choose NRO…")
	applyUIUpdate(t, updates)
	requireTabLabel(t, tab, "Example Homebrew")
	requireTabLabel(t, tab, "Example Author")
	requireTabLabel(t, tab, "1.2.3")
	tap("Use in Forwarder")
	require.Equal(t, "Example Homebrew", findTabEntry(t, forwarder.content, "NX Shell").Text)
	require.Equal(t, "Example Author", findTabEntry(t, forwarder.content, "joel16").Text)
	require.Empty(t, findTabEntry(t, forwarder.content, "/switch/NX-Shell.nro").Text)

	tap("Browse RomFS")
	applyUIUpdate(t, updates)
	requireTabLabel(t, tab, "/")
	var list *browserList
	visitTabWidgets(tab, func(o fyne.CanvasObject) {
		if candidate, ok := o.(*browserList); ok {
			list = candidate
		}
	})
	require.NotNil(t, list)
	view.tabs.picker.SetSelected("Split & rejoin")
	view.tabs.picker.SetSelected("Inspect NRO")
	requireTabLabel(t, tab, "/")
	list.browser.open(0)
	applyUIUpdate(t, updates)
	requireTabLabel(t, tab, "assets")
	list.browser.open(0)
	applyUIUpdate(t, updates)
	requireTabLabel(t, tab, "docs")
	list.Select(0)
	require.Equal(t, "/assets/docs", list.browser.dir)
	requireTabLabel(t, tab, "guide.txt  ·  "+formatBytes(int64(len("embedded documentation"))))
	tap("Copy to computer…")
	applyUIUpdate(t, updates)
	copied, err := os.ReadFile(destination)
	require.NoError(t, err)
	require.Equal(t, "embedded documentation", string(copied))
	tap("Copy to computer…")
	applyUIUpdate(t, updates)
	requireTabLabelContaining(t, tab, "Couldn’t save a copy")
	tap("Up")
	applyUIUpdate(t, updates)
	requireTabLabel(t, tab, "assets")
	tap("App details")
	requireTabLabel(t, tab, "Example Homebrew")
	view.tabs.picker.SetSelected("Split & rejoin")
	window.Resize(fyne.NewSize(960, 720))
	inspect := findVisibleButtonByText(t, tab, "Inspect NRO")
	position := fyne.CurrentApp().Driver().AbsolutePositionForObject(inspect).
		Add(fyne.NewPos(inspect.Size().Width/2, inspect.Size().Height/2))
	dispatchWindowDrop(position, []fyne.URI{storage.NewFileURI(fixture)})
	applyUIUpdate(t, updates)
	requireTabLabel(t, tab, "Example Homebrew")
	unchanged, err := os.ReadFile(fixture)
	require.NoError(t, err)
	require.Equal(t, original, unchanged)
}

func TestInspectNROWithAbsentAndMalformedAssets(t *testing.T) {
	fixture := writeTestNRO(t, nil)
	info, err := inspectNRO(fixture)
	require.NoError(t, err)
	require.Zero(t, info.romSize)
	require.Empty(t, info.title)

	fixture = writeNROFixture(t, nil, nil, make([]byte, 0x50))
	info, err = inspectNRO(fixture)
	require.NoError(t, err)
	_, _, err = info.openRomFS()
	require.Error(t, err)

	fixture = writeNROFixture(t, nil, nil, []byte{1})
	data, err := os.ReadFile(fixture)
	require.NoError(t, err)
	binary.LittleEndian.PutUint64(data[nroHeaderSize+0x28:], ^uint64(0))
	writeTabTestFile(t, fixture, data)
	_, err = inspectNRO(fixture)
	require.ErrorContains(t, err, "out of bounds")
}

func makeInspectableNRO(t *testing.T) string {
	t.Helper()
	metadata := nacp.NewNacp(nil)
	metadata.SetTitle("Example Homebrew")
	metadata.SetAuthor("Example Author")
	metadata.SetVersion("1.2.3")
	img, err := png.Decode(bytes.NewReader(resources.NXKitIcon.Content()))
	require.NoError(t, err)
	var icon bytes.Buffer
	require.NoError(t, jpeg.Encode(&icon, img, nil))
	assets := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(assets, "assets", "docs"), 0o755))
	require.NoError(t, os.Mkdir(filepath.Join(assets, "empty"), 0o755))
	writeTabTestFile(t, filepath.Join(assets, "assets", "docs", "guide.txt"), []byte("embedded documentation"))
	writeTabTestFile(t, filepath.Join(assets, "readme.txt"), []byte("root file"))
	rom := filepath.Join(t.TempDir(), "embedded.romfs")
	require.NoError(t, romfs.Build(assets, rom))
	raw, err := os.ReadFile(rom)
	require.NoError(t, err)
	return writeNROFixture(t, icon.Bytes(), metadata.Buffer(), raw)
}
