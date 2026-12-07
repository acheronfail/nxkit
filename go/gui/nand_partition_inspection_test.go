package gui

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
	"github.com/acheronfail/nxkit/lib/keys"
	"github.com/acheronfail/nxkit/lib/nand"
	"github.com/acheronfail/nxkit/lib/xtsn"
	"github.com/diskfs/go-diskfs/partition/gpt"
	"github.com/stretchr/testify/require"
)

func TestNandPartitionRowKeepsLongNameOnOneLine(t *testing.T) {
	useTabTestApp(t)
	const name = "BCPKG2-3-SafeMode-Main"
	inspect := widget.NewButton("Inspect", func() {})
	row := newNandPartitionRow(name, "BCPKG2  ·  8.0 MiB", inspect)
	window := test.NewTempWindow(t, row)
	window.Resize(fyne.NewSize(320, 120))
	var label *widget.Label
	visitTabWidgets(row, func(object fyne.CanvasObject) {
		if candidate, ok := object.(*widget.Label); ok && candidate.Text == name {
			label = candidate
		}
	})
	require.NotNil(t, label)
	require.Equal(t, fyne.TextWrapOff, label.Wrapping)
	require.Equal(t, fyne.TextTruncateEllipsis, label.Truncation)
	require.Greater(t, label.Size().Width, float32(180))
	require.Less(t, label.Size().Height, float32(40))
}

func TestNandExplorerInspectExportAndRestoreCAL0(t *testing.T) {
	useTabTestApp(t)
	dumpPath := makeNandExplorerTestDump(t)
	dump, err := os.OpenFile(dumpPath, os.O_RDWR, 0600)
	require.NoError(t, err)
	table, err := gpt.Read(dump, 512, 512)
	require.NoError(t, err)
	part := table.Partitions[1]
	start, end := part.Start*nand.SectorSize, (part.End+1)*nand.SectorSize
	cal0 := testCAL0Image(3)
	padded := bytes.Repeat([]byte{0x5a}, int(end-start))
	copy(padded, cal0)
	key := append(bytes.Repeat([]byte{0x23}, 16), bytes.Repeat([]byte{0x45}, 16)...)
	keyset := &keys.Keys{BisKey: [][]byte{key}}
	cipher, err := xtsn.NewXtsnCipher(key[16:], key[:16], 0x4000)
	require.NoError(t, err)
	rawCAL0 := bytes.Clone(padded)
	cipher.Encrypt(rawCAL0, 0)
	_, err = dump.WriteAt(rawCAL0, int64(start))
	require.NoError(t, err)
	require.NoError(t, dump.Close())
	before, err := os.ReadFile(dumpPath)
	require.NoError(t, err)

	rawBackup := filepath.Join(t.TempDir(), "raw.bin")
	imageBackup := filepath.Join(t.TempDir(), "cal0.bin")
	updatedImage := testCAL0Image(7)
	updates := make(chan func(), 1)
	tab := newNandExplorerTab(nandExplorerDependencies{
		chooseFile: func(title string, _ []nativeFileFilter, picked func(string)) {
			if title == "Restore CAL0" {
				picked(imageBackup)
				return
			}
			picked(dumpPath)
		},
		saveFile: func(title, suggested string, _ []nativeFileFilter, picked func(string)) {
			if title == "Export CAL0" {
				require.Equal(t, "PRODINFO.cal0.bin", suggested)
				picked(imageBackup)
				return
			}
			require.Equal(t, "PRODINFO.bin", suggested)
			picked(rawBackup)
		},
		updateUI: func(update func()) { updates <- update },
	})
	t.Cleanup(func() { registerWindowDropHandler(windowDropHandlerNAND, nil) })
	window := test.NewTempWindow(t, newPaddedTabContent(tab))
	window.Resize(fyne.NewSize(480, 560))
	previousWindow := mainWindow
	mainWindow = window
	t.Cleanup(func() { mainWindow = previousWindow })
	tap := func(text string) { test.Tap(findVisibleButtonByText(t, tab, text)) }
	confirm := func(text string) {
		popup, ok := window.Canvas().Overlays().Top().(*widget.PopUp)
		require.True(t, ok)
		test.Tap(findVisibleButtonByText(t, popup.Content, text))
	}
	inspect := func() {
		var other *widget.Accordion
		visitTabWidgets(tab, func(object fyne.CanvasObject) {
			if accordion, ok := object.(*widget.Accordion); ok {
				other = accordion
			}
		})
		require.NotNil(t, other)
		other.Open(0)
		test.Tap(findVisibleButtonByText(t, other.Items[0].Detail, "Inspect"))
		applyUIUpdate(t, updates)
	}

	state.Keys = &keys.Keys{BisKey: [][]byte{bytes.Repeat([]byte{0x11}, 32)}}
	tap("Open read-only…")
	applyUIUpdate(t, updates)
	inspect()
	requireTabLabelContaining(t, tab, "couldn’t be decrypted")
	require.Zero(t, visibleButtonCountByText(tab, "Export CAL0…"))
	require.Zero(t, visibleButtonCountByText(tab, "Restore raw partition…"))
	tap("Export raw partition…")
	applyUIUpdate(t, updates)
	actual, err := os.ReadFile(rawBackup)
	require.NoError(t, err)
	require.Equal(t, rawCAL0, actual)

	state.Keys = keyset
	tap("Partitions")
	inspect()
	requireTabLabel(t, tab, "Body checksum")
	requireTabLabel(t, tab, "Verified")
	tap("Export CAL0…")
	applyUIUpdate(t, updates)
	actual, err = os.ReadFile(imageBackup)
	require.NoError(t, err)
	require.Equal(t, cal0, actual)
	tap("Close dump")

	tap("Open for editing…")
	confirm("Open for editing")
	applyUIUpdate(t, updates)
	inspect()
	require.Equal(t, 1, visibleButtonCountByText(tab, "Restore raw partition…"))
	tap("Restore CAL0…")
	confirm("Cancel")
	require.Empty(t, updates)
	invalidImage := bytes.Clone(updatedImage)
	invalidImage[len(invalidImage)-1] ^= 1
	require.NoError(t, os.WriteFile(imageBackup, invalidImage, 0600))
	tap("Restore CAL0…")
	confirm("Restore")
	applyUIUpdate(t, updates)
	requireTabLabelContaining(t, tab, "CAL0 backup body checksum mismatch")
	actual, err = os.ReadFile(dumpPath)
	require.NoError(t, err)
	require.True(t, bytes.Equal(before, actual))

	require.NoError(t, os.WriteFile(imageBackup, updatedImage, 0600))
	tap("Restore CAL0…")
	confirm("Restore")
	applyUIUpdate(t, updates)
	requireTabLabelContaining(t, tab, "Restored PRODINFO.")
	requireTabLabel(t, tab, "Update count")
	requireTabLabel(t, tab, "7")
	tap("Close dump")
	actual, err = os.ReadFile(dumpPath)
	require.NoError(t, err)
	require.True(t, bytes.Equal(before[:start], actual[:start]))
	require.True(t, bytes.Equal(before[end:], actual[end:]))
	cipher.Decrypt(actual[start:end], 0)
	copy(padded, updatedImage)
	require.Equal(t, padded, actual[start:end])

	opened, err := nand.NewDumpBackend(dumpPath, false)
	require.NoError(t, err)
	t.Cleanup(func() { opened.Close() })
	require.ErrorContains(t, restoreNandPartition(opened, part, &keys.Keys{BisKey: [][]byte{bytes.Repeat([]byte{0x11}, 32)}}, rawBackup, true), "invalid CAL0 backup")
	require.NoError(t, restoreNandPartition(opened, part, nil, rawBackup, true))
	actual, err = os.ReadFile(dumpPath)
	require.NoError(t, err)
	require.True(t, bytes.Equal(before, actual))
}

func TestNandBCPKG2ExportAndRestoreAcrossSplitBoundary(t *testing.T) {
	const sector = 512
	const diskSize = 192 * sector
	const start, end = 40 * sector, 104 * sector
	const split = start + nand.Package2Offset + 0x107
	dir := t.TempDir()
	path := filepath.Join(dir, "dump.bin")
	file, err := os.Create(path)
	require.NoError(t, err)
	require.NoError(t, file.Truncate(diskSize))
	table := &gpt.Table{LogicalSectorSize: sector, PhysicalSectorSize: sector, ProtectiveMBR: true, Partitions: []*gpt.Partition{{
		Index: 1, Start: start / sector, End: end/sector - 1, Name: "BCPKG2-1-Normal-Main",
		Type: gpt.Type("5365DE36-911B-4BB4-8FF9-AA1EBCD73990"),
	}}}
	require.NoError(t, table.Write(file, diskSize))
	original := bytes.Repeat([]byte{0xaa}, end-start)
	sourceImage := testPackage2Image(0x770, 0x12)
	copy(original[nand.Package2Offset:], sourceImage)
	_, err = file.WriteAt(original, start)
	require.NoError(t, err)
	require.NoError(t, file.Close())
	disk, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path+".00", disk[:split], 0600))
	require.NoError(t, os.WriteFile(path+".01", disk[split:], 0600))
	opened, err := nand.NewDumpBackend(path+".00", false)
	require.NoError(t, err)
	t.Cleanup(func() { opened.Close() })
	table, err = gpt.Read(opened, sector, sector)
	require.NoError(t, err)
	part := table.Partitions[0]
	inspection, err := inspectNandPartition(opened, part, nil)
	require.NoError(t, err)
	backedUp, err := io.ReadAll(inspection.image)
	require.NoError(t, err)
	require.Equal(t, sourceImage, backedUp)
	resolvedAlias := filepath.Join(dir, "alias")
	require.NoError(t, os.Link(path+".01", resolvedAlias))
	require.ErrorContains(t, exportNandPartition(opened, inspection.raw, resolvedAlias), "outside the open dump")
	rawBackup := filepath.Join(dir, "raw.bin")
	require.NoError(t, exportNandPartition(opened, inspection.raw, rawBackup))
	backedUp, err = os.ReadFile(rawBackup)
	require.NoError(t, err)
	require.Equal(t, original, backedUp)

	replacement := testPackage2Image(0x650, 0x34)
	imageBackup := filepath.Join(dir, "package2.bin")
	require.NoError(t, os.WriteFile(imageBackup, replacement[:len(replacement)-1], 0600))
	require.ErrorContains(t, restoreNandPartition(opened, part, nil, imageBackup, false), "invalid Package2 size")
	require.NoError(t, os.WriteFile(imageBackup, replacement, 0600))
	require.NoError(t, restoreNandPartition(opened, part, nil, imageBackup, false))
	actual := make([]byte, diskSize)
	_, err = opened.ReadAt(actual, 0)
	require.NoError(t, err)
	patched := bytes.Clone(disk)
	copy(patched[start+nand.Package2Offset:], replacement)
	require.True(t, bytes.Equal(patched, actual))

	require.NoError(t, restoreNandPartition(opened, part, nil, rawBackup, true))
	_, err = opened.ReadAt(actual, 0)
	require.NoError(t, err)
	require.True(t, bytes.Equal(disk, actual))
}

func testCAL0Image(updateCount uint16) []byte {
	body := bytes.Repeat([]byte{byte(updateCount)}, 65)
	data := make([]byte, 0x40+len(body))
	copy(data, "CAL0")
	binary.LittleEndian.PutUint32(data[4:], 8)
	binary.LittleEndian.PutUint32(data[8:], uint32(len(body)))
	binary.LittleEndian.PutUint16(data[14:], updateCount)
	hash := sha256.Sum256(body)
	copy(data[0x20:], hash[:])
	copy(data[0x40:], body)
	return data
}

func testPackage2Image(size int, value byte) []byte {
	data := bytes.Repeat([]byte{value}, size)
	binary.LittleEndian.PutUint32(data[0x100:], uint32(size))
	return data
}
