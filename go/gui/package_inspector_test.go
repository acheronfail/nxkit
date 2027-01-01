package gui

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
	"github.com/acheronfail/nxkit/lib/packagefile"
	"github.com/acheronfail/nxkit/lib/pfs0"
	"github.com/stretchr/testify/require"
)

func TestPackageInspectorWorkflow(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newNXKitTheme())
	dir := t.TempDir()
	path, saved := filepath.Join(dir, "demo.nsp"), filepath.Join(dir, "saved.txt")
	_, err := pfs0.Build(path, []pfs0.BuildEntry{
		{Name: "keep.txt", Data: []byte("export me")},
		{Name: "other.dat", Data: []byte("another entry")},
	})
	require.NoError(t, err)

	updates := make(chan func(), 4)
	deps := inactiveToolsTabDependencies(t)
	deps.updateUI = func(update func()) { updates <- update }
	deps.chooseFile = func(_ string, _ []nativeFileFilter, chosen func(string)) { chosen(path) }
	deps.saveFile = func(_ string, name string, _ []nativeFileFilter, chosen func(string)) {
		require.Equal(t, "keep.txt", name)
		chosen(saved)
	}

	tab := newToolsTab(deps)
	defer tab.close()
	content := tab.content
	test.Tap(findVisibleButtonByText(t, content, "Inspect package"))
	test.Tap(findVisibleButtonByText(t, content, "Choose package…"))
	applyUIUpdate(t, updates)
	requireTabLabelContaining(t, content, "NSP")
	requireTabLabel(t, content, "2 of 2 entries")
	search := findTabEntry(t, content, "Search entries")
	search.SetText("missing")
	requireTabLabel(t, content, "No matches. Try another name or clear the search.")
	search.SetText("KEEP")
	requireTabLabel(t, content, "1 of 2 entries")
	var list *widget.List
	visitTabWidgets(content, func(object fyne.CanvasObject) {
		if browser, ok := object.(*widget.List); ok {
			list = browser
		}
	})
	require.NotNil(t, list)
	list.Select(0)
	test.Tap(findVisibleButtonByText(t, content, "Save entry…"))
	applyUIUpdate(t, updates)
	data, err := os.ReadFile(saved)
	require.NoError(t, err)
	require.Equal(t, "export me", string(data))

	test.Tap(findVisibleButtonByText(t, content, "Verify content"))
	applyUIUpdate(t, updates)
	requireTabLabelContaining(t, content, "0 CNMT content hashes matched")
	test.Tap(findVisibleButtonByText(t, content, "Compare with original…"))
	applyUIUpdate(t, updates)
	requireTabLabelContaining(t, content, "Whole-file SHA-256 matches demo.nsp")
	test.Tap(findVisibleButtonByText(t, content, "Add to queue"))
	requireTabLabel(t, content, "Connect a Switch to install titles.")
	requireTabLabel(t, content, filepath.Base(path))
}

func TestCartridgeToolCanSaveToAnotherFolder(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newNXKitTheme())
	dir, destination := t.TempDir(), t.TempDir()
	folder := filepath.Join(dir, "demo.XCZ")
	original := filepath.Join(dir, "demo.xci")
	require.NoError(t, os.WriteFile(original, []byte("original"), 0600))
	// Minimal XCZ with an empty secure HFS0 directory so the UI test can
	// exercise the real conversion without depending on any console keys.
	const root = 0xf000
	image := make([]byte, root+88+16)
	copy(image[0x100:], "HEAD")
	binary.LittleEndian.PutUint64(image[0x130:], root)
	copy(image[root:], "HFS0")
	binary.LittleEndian.PutUint32(image[root+4:], 1)
	binary.LittleEndian.PutUint32(image[root+8:], 8)
	binary.LittleEndian.PutUint64(image[root+16+8:], 16)
	copy(image[root+16+64:], "secure")
	copy(image[root+88:], "HFS0")
	require.NoError(t, os.Mkdir(folder, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(folder, "00"), image[:root], 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(folder, "01"), image[root:], 0o600))

	updates := make(chan func(), 8)
	deps := inactiveToolsTabDependencies(t)
	deps.updateUI = func(update func()) { updates <- update }
	deps.chooseFolder = func(title string, chosen func(string)) {
		switch title {
		case "Choose a folder containing 00":
			chosen(folder)
		case "Choose an output folder":
			chosen(destination)
		default:
			t.Fatalf("unexpected folder picker %q", title)
		}
	}

	tab := newToolsTab(deps)
	defer tab.close()
	tap := func(text string) { test.Tap(findVisibleButtonByText(t, tab.content, text)) }
	tap("Convert package")
	tap("Choose split folder…")
	requireTabLabel(t, tab.content, "demo.XCZ")
	requireTabLabelContaining(t, tab.content, "already exists")
	tap("Change output folder…")
	tap("Decompress")
	for visibleButtonCountByText(tab.content, "Show output") == 0 {
		applyUIUpdate(t, updates)
	}
	requireTabLabel(t, tab.content, "XCI saved")
	result, err := packagefile.Open(filepath.Join(destination, "demo.xci"))
	require.NoError(t, err)
	result.Close()
	raw, err := os.ReadFile(original)
	require.NoError(t, err)
	require.Equal(t, "original", string(raw))
}
