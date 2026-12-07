package gui

import (
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/acheronfail/nxkit/lib/switchlink"
	"github.com/stretchr/testify/require"
)

func TestSwitchConnectionModeIsExclusiveAndShared(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newNXKitTheme())
	tools, browse, install, files := newSwitchTools(defaultToolsTabDependencies())
	panes := []*fileToolPane{browse, install, files}
	var mode *widget.RadioGroup
	visitTabWidgets(browse.region, func(object fyne.CanvasObject) {
		if choice, ok := object.(*widget.RadioGroup); ok {
			mode = choice
		}
	})
	require.NotNil(t, mode)
	check := func(usb, wifi, disconnect bool) {
		t.Helper()
		for _, pane := range panes {
			seen := map[string]bool{}
			visitTabWidgets(pane.region, func(object fyne.CanvasObject) {
				if button, ok := object.(*widget.Button); ok {
					seen[button.Text] = true
				}
			})
			require.Equal(t, usb, seen["Connect USB"], pane.title)
			require.Equal(t, wifi, seen["Start Wi-Fi pairing"], pane.title)
			require.Equal(t, disconnect, seen["Disconnect"], pane.title)
		}
	}
	check(true, false, false)
	mode.SetSelected("Wi-Fi")
	check(false, true, false)
	for _, pane := range panes {
		requireTabLabel(t, pane.region, "This computer’s local IP address")
	}

	window := test.NewTempWindow(t, container.NewVScroll(browse.region))
	window.Resize(fyne.NewSize(360, 620))
	for _, render := range tools.render {
		render(switchlink.Snapshot{Transport: "Wi-Fi", PairCode: "4321", Address: "192.0.2.5:8080", Diagnostics: "Pairing started"})
	}
	window.Content().Refresh()
	check(false, false, true)
	var code *widget.Label
	visitTabWidgets(browse.region, func(object fyne.CanvasObject) {
		if label, ok := object.(*widget.Label); ok && label.Text == "4321" {
			code = label
		}
	})
	require.NotNil(t, code)
	codeWidth := fyne.MeasureText(code.Text, theme.Size(code.SizeName), code.TextStyle).Width
	require.GreaterOrEqual(t, code.Size().Width, codeWidth+2*theme.InnerPadding())
	tools.update()
	check(false, true, false)
}

func TestConnectedSwitchToolsRequireAConnection(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newNXKitTheme())
	originalNRO := companionNRO
	t.Cleanup(func() { companionNRO = originalNRO })
	companionNRO = nil
	_, _, _, withoutBundle := newSwitchTools(defaultToolsTabDependencies())
	require.False(t, findButtonByText(t, withoutBundle.region, "Update companion").Visible())
	companionNRO = make([]byte, 32)
	copy(companionNRO[16:], "NRO0")
	deps := defaultToolsTabDependencies()
	deps.chooseFile = func(string, []nativeFileFilter, func(string)) {
		t.Fatal("updating the bundled companion should not open a file picker")
	}
	tools, browse, install, copyFile := newSwitchTools(deps)
	search := findTabEntry(t, browse.region, "Search name or title ID")
	refresh := findVisibleButtonByText(t, browse.region, "Refresh")
	choosePackage := findVisibleButtonByText(t, install.region, "Choose package…")
	chooseFile := findVisibleButtonByText(t, copyFile.region, "Choose file…")
	chooseFolder := findVisibleButtonByText(t, copyFile.region, "Choose SD folder…")
	update := findVisibleButtonByText(t, copyFile.region, "Update companion")
	sd := findVisibleButtonByText(t, install.region, "SD card")
	internal := findVisibleButtonByText(t, install.region, "Internal storage")

	checkDisabled := func(controls ...fyne.Disableable) {
		for _, control := range controls {
			require.True(t, control.Disabled())
		}
	}
	checkDisabled(search, refresh, choosePackage, chooseFile, update, chooseFolder, sd, internal)
	requireTabLabel(t, browse.region, "Connect a Switch to browse installed titles.")
	requireTabLabel(t, install.region, "Connect a Switch to install titles.")
	requireTabLabel(t, copyFile.region, "Connect a Switch to send files.")
	install.drop("example.nsz")
	copyFile.drop("example.nro")
	requireTabLabel(t, install.region, "No package selected")
	requireTabLabel(t, copyFile.region, "No file selected")
	require.False(t, findVisibleButtonByText(t, install.region, "Connect USB").Disabled())

	s := switchlink.Snapshot{Transport: "Wi-Fi", Paired: true, Connected: true}
	render := func() {
		tools.snapshot = s
		for _, update := range tools.render {
			update(s)
		}
	}
	render()
	require.False(t, search.Disabled())
	require.False(t, refresh.Disabled())
	require.False(t, choosePackage.Disabled())
	checkDisabled(chooseFile, update, chooseFolder)
	requireTabLabel(t, copyFile.region, "Use NXKit Companion 1.4 or newer to send files.")

	s.Device.FileCopy = true
	render()
	require.False(t, chooseFile.Disabled())
	require.False(t, update.Disabled())
	require.False(t, chooseFolder.Disabled())
	test.Tap(update)

	const mib = 1024 * 1024
	s.Device.Storage = true
	s.Storage = switchlink.StorageInfo{
		SD:       switchlink.Space{Free: 16 * mib, Capacity: 64 * mib},
		Internal: switchlink.Space{Free: 32 * mib, Capacity: 64 * mib},
	}
	s.Inspection = switchlink.PackageInspection{Revision: 1,
		SD:       switchlink.SpaceEstimate{Minimum: mib, Maximum: 20 * mib, Known: true},
		Internal: switchlink.SpaceEstimate{Minimum: mib, Maximum: 20 * mib, Known: true}}
	render()
	require.True(t, sd.Disabled())
	require.False(t, internal.Disabled())
	requireTabLabel(t, install.region, "16.0 MiB free")
	requireTabLabel(t, install.region, "32.0 MiB free")
	requireTabLabel(t, install.region, "Estimated shortfall · 4.0 MiB")

	s.Connected = false
	render()
	checkDisabled(search, refresh, choosePackage, chooseFile, update, chooseFolder, sd, internal)
}

func TestInstallPackageSpaceCheckShowsActivityWhilePending(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newNXKitTheme())
	tools, _, install, _ := newSwitchTools(defaultToolsTabDependencies())
	window := test.NewTempWindow(t, container.NewVScroll(install.region))
	window.Resize(fyne.NewSize(420, 600))
	s := switchlink.Snapshot{Transport: "USB", Connected: true}
	s.Device.Storage = true
	s.Inspection = switchlink.PackageInspection{Revision: 1, Pending: true}

	checkActivity := func(want bool) {
		t.Helper()
		for _, render := range tools.render {
			render(s)
		}
		var activities int
		visitTabWidgets(install.region, func(object fyne.CanvasObject) {
			if activity, ok := object.(*widget.Activity); ok {
				activities++
				require.Positive(t, activity.Size().Width)
				require.Positive(t, activity.Size().Height)
			}
		})
		if want {
			requireTabLabel(t, install.region, "Checking how much space this package needs…")
			require.Equal(t, 1, activities)
		} else {
			require.Zero(t, activities)
		}
	}

	checkActivity(true)
	s.Inspection.Pending = false
	checkActivity(false)
	s.Inspection.Pending = true
	checkActivity(true)
	s.Transport, s.Connected = "", false
	checkActivity(false)
}

func TestBrowseInstalledTitlesShowsArtworkSlotAndGatesDeletion(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newNXKitTheme())
	tools, browse, _, _ := newSwitchTools(defaultToolsTabDependencies())
	s := switchlink.Snapshot{Transport: "USB", Connected: true, CatalogRevision: 1}
	const id = "0100000000000000"
	s.Titles = []switchlink.Title{{ID: id, Name: "Fixture", Contents: []switchlink.Content{{ID: id, Kind: "Base"}}}}
	render := func() {
		tools.snapshot = s
		for _, update := range tools.render {
			update(s)
		}
	}
	render()
	var list *widget.List
	visitTabWidgets(browse.region, func(object fyne.CanvasObject) {
		if titles, ok := object.(*widget.List); ok {
			list = titles
		}
	})
	require.NotNil(t, list)
	row := list.CreateItem().(*fyne.Container)
	list.UpdateItem(0, row)
	require.NotNil(t, row.Objects[0].(*canvas.Image).Resource)
	require.Equal(t, "Fixture  ·  "+id, row.Objects[1].(*widget.Label).Text)
	list.Select(0)
	requireTabLabel(t, browse.region, "Update NXKit Companion to delete installed titles.")

	s.Device.Deletion = true
	render()
	remove := findVisibleButtonByText(t, browse.region, "Delete title…")
	require.False(t, remove.Disabled())
	s.Job = switchlink.Job{ID: 1, Action: "delete", Name: "Fixture", State: "queued"}
	render()
	require.True(t, remove.Disabled())
	requireTabLabel(t, browse.region, "Deleting Fixture…")
	s.Job.State = "complete"
	s.CatalogRevision++
	s.Titles = nil
	render()
	require.Equal(t, 0, list.Length())
	requireTabLabel(t, browse.region, "Deleted Fixture.")
}
