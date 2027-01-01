package gui

import (
	"bytes"
	"encoding/binary"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/storage"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
	"github.com/acheronfail/nxkit/lib/fat/backend/file"
	"github.com/acheronfail/nxkit/lib/fat/fat_auto"
	"github.com/acheronfail/nxkit/lib/keys"
	"github.com/acheronfail/nxkit/lib/nand"
	"github.com/acheronfail/nxkit/lib/xtsn"
	"github.com/diskfs/go-diskfs/partition/gpt"
	"github.com/stretchr/testify/require"
)

const nandFixtureText = "A file in a synthetic NAND dump.\n"

func TestNandExplorerReadOnlyOpenBrowseAndExport(t *testing.T) {
	useTabTestApp(t)
	dumpPath := makeNandExplorerTestDump(t)
	original, err := os.ReadFile(dumpPath)
	require.NoError(t, err)
	destination := filepath.Join(t.TempDir(), "readme.txt")
	badDump := filepath.Join(t.TempDir(), "not-a-dump.bin")
	require.NoError(t, os.WriteFile(badDump, []byte("not a dump"), 0600))
	choice := badDump
	updates := make(chan func(), 1)
	tab := newNandExplorerTab(nandExplorerDependencies{
		chooseFile: func(_ string, _ []nativeFileFilter, picked func(string)) { picked(choice) },
		saveFile: func(_ string, suggested string, _ []nativeFileFilter, picked func(string)) {
			require.Equal(t, "readme.txt", suggested)
			picked(destination)
		},
		updateUI: func(update func()) { updates <- update },
	})
	t.Cleanup(func() { registerWindowDropHandler(windowDropHandlerNAND, nil) })
	window := test.NewTempWindow(t, newPaddedTabContent(tab))
	window.Resize(fyne.NewSize(480, 560))
	previousWindow := mainWindow
	mainWindow = window
	t.Cleanup(func() { mainWindow = previousWindow })

	open := findVisibleButtonByText(t, tab, "Open read-only…")
	test.Tap(findVisibleButtonByText(t, tab, "Open for editing…"))
	popup, ok := window.Canvas().Overlays().Top().(*widget.PopUp)
	require.True(t, ok, "editing should ask for confirmation")
	test.Tap(findVisibleButtonByText(t, popup.Content, "Cancel"))
	require.False(t, open.Disabled())
	require.Empty(t, updates, "canceling should leave the dump unopened")

	test.Tap(open)
	require.True(t, open.Disabled())
	applyUIUpdate(t, updates)
	require.False(t, open.Disabled())
	requireTabLabelContaining(t, tab, "Couldn’t open the dump.")

	choice = dumpPath
	test.Tap(open)
	applyUIUpdate(t, updates)
	requireTabLabel(t, tab, "Read-only")
	requireTabLabel(t, tab, filepath.Base(dumpPath))
	require.Equal(t, 1, visibleButtonCountByText(tab, "Browse"))
	require.Zero(t, visibleButtonCountByText(tab, "Repair partition table…"))

	test.Tap(findVisibleButtonByText(t, tab, "Verify partition table"))
	applyUIUpdate(t, updates)
	requireTabLabel(t, tab, "Partition table is valid.")

	test.Tap(findVisibleButtonByText(t, tab, "Browse"))
	applyUIUpdate(t, updates)
	requireTabLabel(t, tab, "PRODINFOF")
	requireTabLabel(t, tab, "/")
	require.True(t, findVisibleButtonByText(t, tab, "Up").Disabled())
	require.True(t, findVisibleButtonByText(t, tab, "Copy to computer…").Disabled())
	require.Zero(t, visibleButtonCountByText(tab, "Delete…"))
	require.Zero(t, visibleButtonCountByText(tab, "Copy file in…"))

	folder := findNandTestRow(t, tab, "/Backups")
	buttonPosition := fyne.CurrentApp().Driver().AbsolutePositionForObject(folder.open)
	test.TapCanvas(window.Canvas(), buttonPosition.Add(fyne.NewPos(folder.open.Size().Width/2, folder.open.Size().Height/2)))
	requireTabLabel(t, tab, "Backups")
	logs := findNandTestRow(t, tab, "/Backups/Logs")
	test.Tap(logs)
	requireTabLabel(t, tab, "Logs  ·  Folder")
	test.Tap(logs.open)
	requireTabLabel(t, tab, "Logs")
	test.Tap(findVisibleButtonByText(t, tab, "Up"))
	requireTabLabel(t, tab, "Backups")
	test.Tap(findVisibleButtonByText(t, tab, "Up"))
	requireTabLabel(t, tab, "/")

	file := findNandTestRow(t, tab, "/readme.txt")
	require.NotImplements(t, (*fyne.DoubleTappable)(nil), file, "Fyne delays single clicks on double-tappable rows")
	filePosition := fyne.CurrentApp().Driver().AbsolutePositionForObject(file)
	test.TapCanvas(window.Canvas(), filePosition.Add(fyne.NewPos(file.Size().Width/2, file.Size().Height/2)))
	requireTabLabel(t, tab, "readme.txt  ·  "+formatBytes(int64(len(nandFixtureText))))
	test.Tap(findVisibleButtonByText(t, tab, "Copy to computer…"))
	applyUIUpdate(t, updates)
	extracted, err := os.ReadFile(destination)
	require.NoError(t, err)
	require.Equal(t, nandFixtureText, string(extracted))

	destination = dumpPath
	test.Tap(findVisibleButtonByText(t, tab, "Copy to computer…"))
	applyUIUpdate(t, updates)
	requireTabLabelContaining(t, tab, "choose a destination outside the open dump")

	test.Tap(findVisibleButtonByText(t, tab, "Partitions"))
	require.Equal(t, 1, visibleButtonCountByText(tab, "Browse"))
	test.Tap(findVisibleButtonByText(t, tab, "Close dump"))
	require.Same(t, open, findVisibleButtonByText(t, tab, "Open read-only…"))
	actual, err := os.ReadFile(dumpPath)
	require.NoError(t, err)
	require.True(t, bytes.Equal(original, actual), "read-only browsing changed the dump")

	// Open the same disk through the window drop route, with a split across a sector.
	firstPart := dumpPath + ".00"
	partBoundary := len(original)/2 + 1
	require.NoError(t, os.WriteFile(firstPart, original[:partBoundary], 0600))
	require.NoError(t, os.WriteFile(dumpPath+".01", original[partBoundary:], 0600))
	require.NoError(t, os.WriteFile(dumpPath+".01.bak", []byte("unrelated"), 0600))
	setActiveWindowDropHandler(windowDropHandlerNAND)
	t.Cleanup(func() { setActiveWindowDropHandler("") })
	position := fyne.CurrentApp().Driver().AbsolutePositionForObject(tab).Add(fyne.NewPos(20, 20))
	dispatchWindowDrop(position, []fyne.URI{storage.NewFileURI(firstPart)})
	applyUIUpdate(t, updates)
	requireTabLabel(t, tab, "Read-only")
	requireTabLabel(t, tab, filepath.Base(firstPart))
	test.Tap(findVisibleButtonByText(t, tab, "Browse"))
	applyUIUpdate(t, updates)
	test.Tap(findNandTestRow(t, tab, "/readme.txt"))
	destination = dumpPath + ".01"
	test.Tap(findVisibleButtonByText(t, tab, "Copy to computer…"))
	applyUIUpdate(t, updates)
	requireTabLabelContaining(t, tab, "choose a destination outside the open dump")
	test.Tap(findVisibleButtonByText(t, tab, "Close dump"))
	secondPart, err := os.ReadFile(destination)
	require.NoError(t, err)
	require.True(t, bytes.Equal(original[partBoundary:], secondPart), "export changed a split part")

	require.NoError(t, os.Rename(destination, dumpPath+".02"))
	choice = firstPart
	test.Tap(open)
	applyUIUpdate(t, updates)
	requireTabLabelContaining(t, tab, "missing dump part rawnand.bin.01")

	choice = dumpPath
	test.Tap(findVisibleButtonByText(t, tab, "Open for editing…"))
	popup, ok = window.Canvas().Overlays().Top().(*widget.PopUp)
	require.True(t, ok)
	test.Tap(findVisibleButtonByText(t, popup.Content, "Open for editing"))
	applyUIUpdate(t, updates)
	requireTabLabel(t, tab, "Editing enabled")
	repair := findVisibleButtonByText(t, tab, "Repair partition table…")
	require.False(t, repair.Disabled())
	test.Tap(repair)
	popup, ok = window.Canvas().Overlays().Top().(*widget.PopUp)
	require.True(t, ok, "repair should ask for confirmation")
	require.Equal(t, widget.DangerImportance, findVisibleButtonByText(t, popup.Content, "Repair").Importance)
	test.Tap(findVisibleButtonByText(t, popup.Content, "Cancel"))
	require.Empty(t, updates, "canceling should leave the dump unrepaired")

	test.Tap(findVisibleButtonByText(t, tab, "Browse"))
	applyUIUpdate(t, updates)
	require.False(t, findVisibleButtonByText(t, tab, "New folder…").Disabled())
	sourceRow := findNandTestRow(t, tab, "/readme.txt")
	targetRow := findNandTestRow(t, tab, "/Backups")
	dropPosition := fyne.CurrentApp().Driver().AbsolutePositionForObject(targetRow).
		Add(fyne.NewPos(targetRow.Size().Width/2, targetRow.Size().Height/2))
	sourceRow.Dragged(&fyne.DragEvent{PointEvent: fyne.PointEvent{AbsolutePosition: dropPosition}})
	sourceRow.DragEnd()
	applyUIUpdate(t, updates)
	test.Tap(findNandTestRow(t, tab, "/Backups").open)
	findNandTestRow(t, tab, "/Backups/readme.txt")
	test.Tap(findVisibleButtonByText(t, tab, "Close dump"))

	test.Tap(open)
	applyUIUpdate(t, updates)
	requireTabLabel(t, tab, "Read-only")
	require.Zero(t, visibleButtonCountByText(tab, "Repair partition table…"))
	test.Tap(findVisibleButtonByText(t, tab, "Close dump"))
}

func TestNandExplorerEncryptedPartitionCanBeRetriedAfterAddingKeys(t *testing.T) {
	useTabTestApp(t)
	dumpPath := makeNandExplorerTestDump(t)
	image, err := os.ReadFile(dumpPath)
	require.NoError(t, err)
	dump, err := os.Open(dumpPath)
	require.NoError(t, err)
	table, err := gpt.Read(dump, int(nand.SectorSize), int(nand.SectorSize))
	require.NoError(t, dump.Close())
	require.NoError(t, err)
	part := table.Partitions[0]
	// Exercise the key order produced by older versions of createnand.
	key := append(bytes.Repeat([]byte{0x23}, 16), bytes.Repeat([]byte{0x45}, 16)...)
	cipher, err := xtsn.NewXtsnCipher(key[:16], key[16:], 16384)
	require.NoError(t, err)
	cipher.Encrypt(image[part.Start*nand.SectorSize:(part.End+1)*nand.SectorSize], 0)
	require.NoError(t, os.WriteFile(dumpPath, image, 0600))

	updates := make(chan func(), 1)
	tab := newNandExplorerTab(nandExplorerDependencies{
		chooseFile: func(_ string, _ []nativeFileFilter, picked func(string)) { picked(dumpPath) },
		updateUI:   func(update func()) { updates <- update },
	})
	t.Cleanup(func() { registerWindowDropHandler(windowDropHandlerNAND, nil) })
	test.Tap(findVisibleButtonByText(t, tab, "Open read-only…"))
	applyUIUpdate(t, updates)

	browse := findVisibleButtonByText(t, tab, "Browse")
	test.Tap(browse)
	applyUIUpdate(t, updates)
	requireTabLabelContaining(t, tab, "choose prod.keys in Settings")

	state.Keys = &keys.Keys{BisKey: [][]byte{key}}
	test.Tap(browse)
	applyUIUpdate(t, updates)
	requireTabLabel(t, tab, "/")
	findNandTestRow(t, tab, "/readme.txt")
	test.Tap(findVisibleButtonByText(t, tab, "Close dump"))
	actual, err := os.ReadFile(dumpPath)
	require.NoError(t, err)
	require.True(t, bytes.Equal(image, actual), "browsing changed the encrypted dump")
}

func findNandTestRow(t *testing.T, root fyne.CanvasObject, name string) *browserRow {
	t.Helper()
	var row *browserRow
	var walk func(fyne.CanvasObject)
	walk = func(o fyne.CanvasObject) {
		switch v := o.(type) {
		case *browserRow:
			if v.index >= 0 && path.Join(v.browser.dir, v.name.Text) == name {
				row = v
			}
		case fyne.Widget:
			for _, c := range test.WidgetRenderer(v).Objects() {
				walk(c)
			}
		case *fyne.Container:
			for _, c := range v.Objects {
				walk(c)
			}
		}
	}
	visitTabWidgets(root, func(o fyne.CanvasObject) {
		if l, ok := o.(*browserList); ok {
			walk(l)
		}
	})
	require.NotNil(t, row, "missing %s", name)
	return row
}

func requireTabLabelContaining(t *testing.T, root fyne.CanvasObject, text string) {
	t.Helper()
	var found bool
	visitTabWidgets(root, func(obj fyne.CanvasObject) {
		if label, ok := obj.(*widget.Label); ok && strings.Contains(label.Text, text) {
			found = true
		}
	})
	require.True(t, found, "missing status %q", text)
}

func makeNandExplorerTestDump(t *testing.T) string {
	t.Helper()
	const sector = int64(nand.SectorSize)
	const volumeSectors = 256
	const start = uint64(64)
	const end = start + volumeSectors - 1
	dumpPath := filepath.Join(t.TempDir(), "rawnand.bin")
	dump, err := os.OpenFile(dumpPath, os.O_CREATE|os.O_RDWR|os.O_EXCL, 0600)
	require.NoError(t, err)
	defer dump.Close()
	dumpSize := (int64(end) + 130) * sector
	require.NoError(t, dump.Truncate(dumpSize))
	table := &gpt.Table{
		LogicalSectorSize: int(sector), PhysicalSectorSize: int(sector), ProtectiveMBR: true,
		Partitions: []*gpt.Partition{
			{
				Index: 1, Start: start, End: end, Name: "PRODINFOF",
				Type: gpt.Type("F3056AEC-5449-494C-9F2C-5FDCB75B6E6E"),
			},
			{
				Index: 2, Start: end + 1, End: end + 32, Name: "PRODINFO",
				Type: gpt.Type("98109E25-64E2-4C95-8A77-414916F5BCEB"),
			},
		},
	}
	require.NoError(t, table.Write(dump, dumpSize))
	// Format a small FAT12 volume with two FAT copies.
	boot := make([]byte, sector)
	copy(boot[:3], []byte{0xeb, 0x3c, 0x90})
	binary.LittleEndian.PutUint16(boot[11:13], uint16(sector))
	boot[13] = 1
	binary.LittleEndian.PutUint16(boot[14:16], 1)
	boot[16] = 2
	binary.LittleEndian.PutUint16(boot[17:19], 16)
	binary.LittleEndian.PutUint16(boot[19:21], volumeSectors)
	boot[21] = 0xf8
	binary.LittleEndian.PutUint16(boot[22:24], 1)
	boot[36], boot[38] = 0x80, 0x29
	copy(boot[43:54], "NO NAME    ")
	copy(boot[54:62], "FAT12   ")
	binary.LittleEndian.PutUint16(boot[510:512], 0xaa55)
	offset := int64(start) * sector
	_, err = dump.WriteAt(boot, offset)
	require.NoError(t, err)
	for _, fatOffset := range []int64{sector, 2 * sector} {
		_, err = dump.WriteAt([]byte{0xf8, 0xff, 0xff}, offset+fatOffset)
		require.NoError(t, err)
	}

	volume, err := fat_auto.Open(file.New(dump, false), offset)
	require.NoError(t, err)
	require.NoError(t, volume.Mkdir("/Backups"))
	require.NoError(t, volume.Mkdir("/Backups/Logs"))
	f, err := volume.OpenFile("/readme.txt", os.O_CREATE|os.O_RDWR)
	require.NoError(t, err)
	_, err = f.WriteAt([]byte(nandFixtureText), 0)
	require.NoError(t, err)
	require.NoError(t, f.Close())
	return dumpPath
}
