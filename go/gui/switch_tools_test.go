package gui

import (
	"os"
	"path/filepath"
	"runtime"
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
	tools, _, _, _ := newSwitchTools(defaultToolsTabDependencies())
	connection := tools.connectionControls(tools.deps, nil, func() ([]string, error) { return []string{"192.0.2.17"}, nil })
	var mode *widget.RadioGroup
	visitTabWidgets(connection, func(object fyne.CanvasObject) {
		if choice, ok := object.(*widget.RadioGroup); ok {
			mode = choice
		}
	})
	require.NotNil(t, mode)
	check := func(usb, wifi, disconnect bool) {
		t.Helper()
		seen := map[string]bool{}
		visitTabWidgets(connection, func(object fyne.CanvasObject) {
			if button, ok := object.(*widget.Button); ok {
				seen[button.Text] = true
			}
		})
		require.Equal(t, usb, seen["Connect USB"])
		require.Equal(t, wifi, seen["Start Wi-Fi pairing"])
		require.Equal(t, disconnect, seen["Cancel connection"])
	}
	check(true, false, false)
	mode.SetSelected("Wi-Fi")
	check(false, true, false)
	requireTabLabel(t, connection, "Use the same network as your Switch.")

	window := test.NewTempWindow(t, container.NewVScroll(connection))
	window.Resize(fyne.NewSize(360, 620))
	for _, render := range tools.render {
		render(switchlink.Snapshot{Transport: "Wi-Fi", PairCode: "4321", Address: "192.0.2.5:8080", Diagnostics: "Pairing started"})
	}
	window.Content().Refresh()
	check(false, false, true)
	var code *widget.Label
	visitTabWidgets(connection, func(object fyne.CanvasObject) {
		if label, ok := object.(*widget.Label); ok && label.Text == "4321" {
			code = label
		}
	})
	require.NotNil(t, code)
	codeWidth := fyne.MeasureText(code.Text, theme.Size(code.SizeName), code.TextStyle).Width
	require.GreaterOrEqual(t, code.Size().Width, codeWidth+2*theme.InnerPadding())
	tools.connectionErr = "Could not start Wi-Fi pairing. Address unavailable."
	tools.update()
	requireTabLabel(t, connection, tools.connectionErr)
	mode.SetSelected("USB")
	check(true, false, false)
	require.Empty(t, tools.connectionErr)
	tools.session = &switchlink.Session{}
	tools.stop = make(chan struct{})
	tools.session.Close()
	tools.update()
	require.Nil(t, tools.session)
	check(true, false, false)
	mode.SetSelected("Wi-Fi")
	tools.update()
	check(false, true, false)
}

func TestConnectedSwitchToolsRequireAConnection(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newNXKitTheme())
	originalNRO := companionNRO
	t.Cleanup(func() { companionNRO = originalNRO })
	companionNRO = nil
	withoutBundle, _, _, _ := newSwitchTools(defaultToolsTabDependencies())
	require.False(t, findButtonByText(t, withoutBundle.connection(withoutBundle.deps, nil), "Update companion").Visible())
	companionNRO = make([]byte, 32)
	copy(companionNRO[16:], "NRO0")
	deps := defaultToolsTabDependencies()
	deps.chooseFile = func(string, []nativeFileFilter, func(string)) {
		t.Fatal("updating the bundled companion should not open a file picker")
	}
	tools, browse, install, copyFile := newSwitchTools(deps)
	refresh := findVisibleButtonByText(t, browse.region, "Refresh")
	addFiles := findVisibleButtonByText(t, install.action, "Add files…")
	chooseFile := findVisibleButtonByText(t, copyFile.region, "Choose file…")
	chooseFolder := findVisibleButtonByText(t, copyFile.region, "Choose SD folder…")
	connection := tools.connection(deps, nil)
	update := findButtonByText(t, connection, "Update companion")
	require.False(t, update.Visible())
	checkDisabled := func(controls ...fyne.Disableable) {
		for _, control := range controls {
			require.True(t, control.Disabled())
		}
	}
	checkDisabled(refresh, chooseFile, update, chooseFolder)
	require.False(t, addFiles.Disabled(), "files can be selected before connecting")
	require.NotNil(t, findVisibleButtonByText(t, connection, "Connect USB"))
	requireTabLabel(t, install.region, "Drop files here")
	checkDisabled(findButtonByText(t, copyFile.region, "Copy file"))
	install.drop("example.nsz")
	copyFile.drop("example.nro")
	require.Empty(t, tools.installs.files)
	requireTabLabelContaining(t, install.region, "example.nsz")
	require.False(t, findVisibleButtonByText(t, connection, "Connect USB").Disabled())

	s := switchlink.Snapshot{Transport: "Wi-Fi", Paired: true, Connected: true}
	render := func() {
		tools.snapshot = s
		for _, update := range tools.render {
			update(s)
		}
	}
	render()
	search := findTabEntry(t, browse.region, "Search name or title ID")
	require.False(t, search.Disabled())
	require.False(t, refresh.Disabled())
	require.False(t, addFiles.Disabled())
	checkDisabled(chooseFile, update, chooseFolder)
	requireTabLabel(t, copyFile.region, "Use NXKit Companion 1.4 or newer to copy files to the SD card.")

	s.Device.FileCopy = true
	render()
	require.True(t, findButtonByText(t, copyFile.region, "Copy file").Disabled())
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
	tools.installs.files = []string{"demo.nsz"}
	render()
	run := findVisibleButtonByText(t, install.region, "Install")
	require.True(t, run.Disabled())
	requireTabLabelContaining(t, install.region, "Need up to 4.0 MiB more")
	tools.installs.target = "nand"
	render()
	require.False(t, run.Disabled())
	requireTabLabelContaining(t, install.region, "32.0 MiB free")

	s.Connected = false
	render()
	checkDisabled(search, refresh, chooseFile, update, chooseFolder)
	require.False(t, addFiles.Disabled(), "files can be selected before connecting")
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
			requireTabLabel(t, install.region, "Checking available space…")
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

func TestSDCardSelectsUploadFoldersFromPickerAndDrop(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newNXKitTheme())
	folder := t.TempDir()
	file := filepath.Join(folder, "00")
	require.NoError(t, os.WriteFile(file, nil, 0600))
	deps := defaultToolsTabDependencies()
	deps.chooseFolder = func(title string, pick func(string)) {
		require.Equal(t, "Choose a folder to copy", title)
		pick(folder)
	}
	tools, _, _, pane := newSwitchTools(deps)
	choose := findButtonByText(t, pane.region, "Choose folder…")
	findOverwrite := func() *widget.Check {
		var overwrite *widget.Check
		visitTabWidgets(pane.region, func(object fyne.CanvasObject) {
			if check, ok := object.(*widget.Check); ok && check.Text == "Overwrite existing file" {
				overwrite = check
			}
		})
		return overwrite
	}
	render := func(device switchlink.Device) {
		s := switchlink.Snapshot{Connected: true, Device: device}
		tools.snapshot = s
		for _, update := range tools.render {
			update(s)
		}
	}
	device := switchlink.Device{FileCopy: true}
	render(device)
	require.True(t, choose.Disabled())
	pane.drop(folder)
	require.False(t, choose.Visible())
	requireTabLabel(t, pane.region, "Use NXKit Companion 1.15 or newer to copy folders.")

	device.FolderCopy = true
	render(device)
	require.True(t, choose.Visible())
	require.False(t, choose.Disabled())
	test.Tap(choose)
	render(device)
	requireTabLabel(t, pane.region, folder)
	require.False(t, findVisibleButtonByText(t, pane.region, "Copy folder").Disabled())

	pane.drop(file)
	render(device)
	requireTabLabel(t, pane.region, file)
	require.False(t, findVisibleButtonByText(t, pane.region, "Copy file").Disabled())
	require.Nil(t, findOverwrite())
	device.FileReplace = true
	render(device)
	overwrite := findOverwrite()
	require.NotNil(t, overwrite)
	require.False(t, overwrite.Checked)
	test.Tap(overwrite)
	require.True(t, overwrite.Checked)
	pane.drop(folder)
	render(device)
	require.False(t, findVisibleButtonByText(t, pane.region, "Copy folder").Disabled())
	require.False(t, overwrite.Visible())
	require.False(t, overwrite.Checked)
}

func TestSDCardEnablesFileActionsForCurrentListing(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newNXKitTheme())
	tools, _, _, pane := newSwitchTools(defaultToolsTabDependencies())
	s := switchlink.Snapshot{Connected: true, Device: switchlink.Device{FileCopy: true, SDFiles: true}}
	s.Folders = switchlink.FolderListing{Revision: 1, Path: "switch", Entries: []switchlink.SDEntry{
		{Name: "apps", IsFolder: true}, {Name: "settings.ini"},
	}}
	render := func() {
		tools.snapshot = s
		for _, update := range tools.render {
			update(s)
		}
	}
	render()
	download := findButtonByText(t, pane.region, "Copy to computer…")
	remove := findButtonByText(t, pane.region, "Delete file…")
	var list *browserList
	visitTabWidgets(pane.region, func(object fyne.CanvasObject) {
		if browser, ok := object.(*browserList); ok {
			list = browser
		}
	})
	require.NotNil(t, list)
	require.Equal(t, 2, list.Length())
	row := list.CreateItem().(*browserRow)
	list.UpdateItem(0, row)
	require.Equal(t, theme.FolderIcon(), row.icon.Resource)
	list.UpdateItem(1, row)
	require.Equal(t, theme.FileIcon(), row.icon.Resource)
	require.Equal(t, "settings.ini", row.name.Text)
	checkDisabled := func(disabled bool) {
		t.Helper()
		require.Equal(t, disabled, download.Disabled())
		require.Equal(t, disabled, remove.Disabled())
	}
	list.Select(0)
	checkDisabled(true)
	requireTabLabel(t, pane.region, "apps  ·  Folder")
	list.Select(1)
	checkDisabled(false)
	seen := false
	visitTabWidgets(pane.region, func(o fyne.CanvasObject) {
		if o == download {
			seen = true
		}
	})
	require.True(t, seen, "a selected file should expose the copy action")
	s.Job = switchlink.Job{ID: 1, Action: "sd-delete", Name: "settings.ini", State: "running"}
	render()
	checkDisabled(true)
	requireTabLabel(t, pane.region, "Deleting file…")
	s.Job.State = "complete"
	s.Folders = switchlink.FolderListing{Revision: 2, Path: "switch", Pending: true}
	render()
	checkDisabled(true)
	require.Zero(t, list.Length())
	requireTabLabel(t, pane.region, "Reading SD card…")
	s.Folders.Pending = false
	render()
	requireTabLabel(t, pane.region, "This folder is empty.")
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
	search := findTabEntry(t, browse.region, "Search name or title ID")
	search.SetText("missing")
	requireTabLabel(t, browse.region, "No matches. Try another name or title ID.")
	require.Zero(t, list.Length())
	search.SetText("fix")
	requireTabLabel(t, browse.region, "1 of 1 title")
	search.SetText("")
	requireTabLabel(t, browse.region, "1 installed title")
	require.Equal(t, 1, list.Length())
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
	requireTabLabel(t, browse.region, "Title deleted")
	requireTabLabel(t, browse.region, "Fixture")
	test.Tap(findVisibleButtonByText(t, browse.region, "Dismiss"))
	require.Nil(t, browse.job)
}

func TestSaveBackupControlsFollowTheConnectedSwitch(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newNXKitTheme())
	tools := &switchTools{connectMode: "USB"}
	pane := tools.savesPane(defaultToolsTabDependencies())
	export := findButtonByText(t, pane.region, "Export all…")
	choose := findButtonByText(t, pane.region, "Choose backup…")
	restore := findButtonByText(t, pane.region, "Restore saves…")
	require.True(t, export.Disabled())
	require.True(t, choose.Disabled())
	require.True(t, restore.Disabled())

	render := func(s switchlink.Snapshot) {
		for _, update := range tools.render {
			update(s)
		}
	}
	snapshot := switchlink.Snapshot{Connected: true, Transport: "USB"}
	render(snapshot)
	require.True(t, choose.Disabled(), "an older companion cannot handle backups")
	snapshot.Device.SaveBackups = true
	snapshot.Saves = switchlink.SaveInventory{Revision: 1, Pending: true}
	render(snapshot)
	require.True(t, export.Disabled())
	snapshot.Saves.Pending = false
	snapshot.Saves.Entries = []switchlink.SaveEntry{{TitleID: "0100000000000001", ProfileID: switchlink.SharedSaveProfile}}
	render(snapshot)
	require.False(t, export.Disabled(), "a shared save can be exported")
	require.Equal(t, "Export…", export.Text)
	visitTabWidgets(pane.region, func(obj fyne.CanvasObject) {
		if button, ok := obj.(*widget.Button); ok {
			require.NotContains(t, []string{"Choose title…", "Restore saves…"}, button.Text)
		}
	})
	require.False(t, choose.Disabled())
	require.True(t, restore.Disabled(), "restore requires a verified backup")

	snapshot.Job = switchlink.Job{ID: 1, Action: "save-export", State: "running"}
	render(snapshot)
	require.True(t, export.Disabled())
	require.True(t, choose.Disabled())
	require.Equal(t, "Preparing…", pane.job.progress)
}

func TestSaveBackupPreviewAndTitlePickerShowWhatWillBeExported(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newNXKitTheme())
	tools := &switchTools{connectMode: "USB"}
	pane := tools.savesPane(defaultToolsTabDependencies())
	window := test.NewTempWindow(t, container.NewVScroll(pane.region))
	window.Resize(fyne.NewSize(610, 720))
	previousWindow := mainWindow
	mainWindow = window
	t.Cleanup(func() { mainWindow = previousWindow })

	const known = "0100000000000001"
	const unknown = "0100000000000002"
	const alice = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const bob = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	snapshot := switchlink.Snapshot{
		Connected: true, Transport: "USB", CatalogRevision: 1, Device: switchlink.Device{SaveBackups: true},
		Titles: []switchlink.Title{{ID: known, Name: "Fixture", Version: "1.2.3"}},
		Saves: switchlink.SaveInventory{
			Revision: 1,
			Profiles: []switchlink.SaveProfile{{ID: alice, Name: "Alice"}, {ID: bob, Name: "Bob"}},
			Entries: []switchlink.SaveEntry{
				{TitleID: known, ProfileID: bob},
				{TitleID: known, ProfileID: alice},
				{TitleID: unknown, ProfileID: switchlink.SharedSaveProfile},
			},
		},
	}
	render := func() {
		tools.snapshot = snapshot
		for _, update := range tools.render {
			update(snapshot)
		}
	}
	render()
	requireTabLabel(t, pane.region, "3 saves across 2 titles · 2 users · 1 shared save")
	requireTabLabel(t, pane.region, "2 saves · Alice, Bob")
	requireTabLabel(t, pane.region, "1 save · Shared device saves")

	test.Tap(findVisibleButtonByText(t, pane.region, "Choose title…"))
	popup, ok := window.Canvas().Overlays().Top().(*widget.PopUp)
	require.True(t, ok)
	search := findTabEntry(t, popup.Content, "Search by title name or ID")
	var list *widget.List
	visitTabWidgets(popup.Content, func(object fyne.CanvasObject) {
		if titles, ok := object.(*widget.List); ok {
			list = titles
		}
	})
	require.NotNil(t, list)
	search.SetText(known)
	require.Equal(t, 1, list.Length())
	row := list.CreateItem().(*fyne.Container)
	list.UpdateItem(0, row)
	require.NotNil(t, row.Objects[0].(*canvas.Image).Resource)
	requireTabLabel(t, row, "Fixture · "+known+" · 1.2.3")
	requireTabLabel(t, row, "2 saves · Alice, Bob")

	snapshot.CatalogRevision++
	snapshot.Titles[0].Name = "Renamed fixture"
	render()
	list.UpdateItem(0, row)
	requireTabLabel(t, row, "Renamed fixture · "+known+" · 1.2.3")
	list.Select(0)
	render()
	requireTabLabel(t, pane.region, "2 saves across 1 title · 2 users")
	require.False(t, findVisibleButtonByText(t, pane.region, "Export title…").Disabled())
}

func TestLinuxUSBAccessHelpOncePerSession(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux udev instructions")
	}
	app := test.NewTempApp(t)
	app.Settings().SetTheme(newNXKitTheme())
	tools, _, _, _ := newSwitchTools(defaultToolsTabDependencies())
	connection := tools.connection(tools.deps, nil)
	window := test.NewTempWindow(t, container.NewVScroll(connection))
	window.Resize(fyne.NewSize(640, 540))
	previous := mainWindow
	mainWindow = window
	t.Cleanup(func() { mainWindow = previous })
	render := func(s switchlink.Snapshot) {
		for _, update := range tools.render {
			update(s)
		}
	}
	overlays := window.Canvas().Overlays()
	waiting := switchlink.Snapshot{Transport: "USB", USBIssue: "Other USB error"}
	render(waiting)
	require.Nil(t, overlays.Top())
	denied := switchlink.Snapshot{Transport: "USB", USBIssue: "Access denied", USBAccessDenied: true}
	render(denied)
	popup := overlays.Top().(*widget.PopUp)
	require.NotNil(t, findButtonByText(t, popup.Content, "Set up udev"))
	test.Tap(findButtonByText(t, popup.Content, "Copy commands"))
	require.Equal(t, usbAccessCommands, app.Clipboard().Content())
	test.Tap(findButtonByText(t, popup.Content, "Close"))
	render(denied)
	render(waiting)
	render(denied)
	require.Nil(t, overlays.Top())
	test.Tap(findVisibleButtonByText(t, connection, "USB permissions…"))
	require.NotNil(t, overlays.Top())
	test.Tap(findButtonByText(t, overlays.Top().(*widget.PopUp).Content, "Close"))
	render(switchlink.Snapshot{})
	render(denied)
	require.NotNil(t, overlays.Top())
}

func TestBrowseUpdateRemovalShowsFallbackAndRequiresCurrentCatalog(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newNXKitTheme())
	tools, browse, _, _ := newSwitchTools(defaultToolsTabDependencies())
	const id = "010013c00e930000"
	s := switchlink.Snapshot{Connected: true, CatalogRevision: 1, Titles: []switchlink.Title{{ID: id, Name: "Fixture", Contents: []switchlink.Content{
		{ID: id, Kind: "Base", Storage: "Internal"},
		{ID: "010013c00e930800", Kind: "Update", Version: 851968, Storage: "SD card"},
	}}}}
	render := func() {
		tools.snapshot = s
		for _, r := range tools.render {
			r(s)
		}
	}
	render()
	var list *widget.List
	visitTabWidgets(browse.region, func(obj fyne.CanvasObject) {
		if l, ok := obj.(*widget.List); ok {
			list = l
		}
	})
	require.NotNil(t, list)
	list.Select(0)
	requireTabLabelContaining(t, browse.region, "Update NXKit Companion to 1.22")
	require.Zero(t, visibleButtonCountByText(browse.region, "Remove update…"))
	s.Device.Rollback = true
	render()
	requireTabLabelContaining(t, browse.region, "No older update is installed.")
	require.Zero(t, visibleButtonCountByText(browse.region, "Reset required version…"))
	s.Device.LaunchReset = true
	render()
	reset := findVisibleButtonByText(t, browse.region, "Reset required version…")
	require.False(t, reset.Disabled())
	requireTabLabelContaining(t, browse.region, "Match the required version to v851968.")
	remove := findVisibleButtonByText(t, browse.region, "Remove update…")
	require.False(t, remove.Disabled())
	s.CatalogPending = true
	render()
	require.True(t, remove.Disabled())
	require.True(t, reset.Disabled())
	s.CatalogPending = false
	s.CatalogRevision++
	s.Titles[0].Contents = append(s.Titles[0].Contents, switchlink.Content{ID: "010013c00e930800", Kind: "Update", Storage: "SD card", Version: 655360})
	render()
	list.Select(0)
	requireTabLabelContaining(t, browse.region, "Removing v851968 returns to update v655360")
	s.Job = switchlink.Job{ID: 1, Action: "rollback", State: "queued", Name: "Fixture"}
	render()
	require.True(t, remove.Disabled())
	requireTabLabel(t, browse.region, "Removing update for Fixture…")
	s.Job = switchlink.Job{}
	s.CatalogRevision++
	s.Titles[0].Contents = s.Titles[0].Contents[:1]
	render()
	list.Select(0)
	require.Zero(t, visibleButtonCountByText(browse.region, "Remove update…"))
	requireTabLabelContaining(t, browse.region, "Match the required version to v0.")
	require.False(t, reset.Disabled())
	window := test.NewTempWindow(t, browse.region)
	previous := mainWindow
	mainWindow = window
	t.Cleanup(func() { mainWindow = previous })
	tools.session = &switchlink.Session{}
	test.Tap(reset)
	popup := window.Canvas().Overlays().Top().(*widget.PopUp)
	require.NotNil(t, findButtonByText(t, popup.Content, "Reset to v0"))
	test.Tap(findButtonByText(t, popup.Content, "Cancel"))
	require.Nil(t, window.Canvas().Overlays().Top())
}

func TestLaunchWarningChoicesAndTimeout(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newNXKitTheme())
	window := test.NewTempWindow(t, widget.NewLabel("Browse installed titles"))
	previous := mainWindow
	mainWindow = window
	t.Cleanup(func() { mainWindow = previous })
	job := switchlink.Job{ID: 2, Action: "rollback", Name: "Silksong", State: "running", Phase: "launch-warning", LaunchWarning: "0x00015810",
		Versions: switchlink.UpdateRollback{Remove: switchlink.Content{Version: 851968}, Keep: switchlink.Content{Kind: "Base"}}}
	var decisions []bool
	overlays := window.Canvas().Overlays()
	for _, choice := range []string{"Restore update", "Finish removal"} {
		confirmLaunchWarning(job, func(ok bool) { decisions = append(decisions, ok) })
		popup := overlays.Top().(*widget.PopUp)
		test.Tap(findButtonByText(t, popup.Content, choice))
	}
	require.Equal(t, []bool{false, true}, decisions)
	tools := &switchTools{session: &switchlink.Session{}}
	render := tools.jobPrompt()
	s := switchlink.Snapshot{Connected: true, Job: job}
	render(s)
	first := overlays.Top()
	require.NotNil(t, first)
	render(s)
	require.Same(t, first, overlays.Top())
	s.Job.State, s.Job.LaunchWarning = "canceled", ""
	render(s)
	require.Nil(t, overlays.Top())
}

func TestConnectionAddressRecoveryAndBusyDisconnect(t *testing.T) {
	useTabTestApp(t)
	tools, _, _, _ := newSwitchTools(defaultToolsTabDependencies())
	var addresses []string
	controls := tools.connectionControls(tools.deps, nil, func() ([]string, error) { return addresses, nil })
	tools.connectMode = "Wi-Fi"
	tools.update()
	start := findVisibleButtonByText(t, controls, "Start Wi-Fi pairing")
	require.True(t, start.Disabled())
	requireTabLabel(t, controls, "Connect to a local network, then select Refresh.")
	refresh := findVisibleButtonByText(t, controls, "Refresh")
	addresses = []string{"192.0.2.10"}
	test.Tap(refresh)
	require.False(t, start.Disabled())
	requireTabLabel(t, controls, addresses[0])
	var selector *widget.Select
	findSelector := func(o fyne.CanvasObject) {
		if s, ok := o.(*widget.Select); ok {
			selector = s
		}
	}
	visitTabWidgets(controls, findSelector)
	require.Nil(t, selector)
	addresses = append(addresses, "192.0.2.20")
	test.Tap(refresh)
	visitTabWidgets(controls, findSelector)
	require.NotNil(t, selector)
	selector.SetSelected(addresses[1])
	test.Tap(refresh)
	require.Equal(t, addresses[1], tools.pairAddress)
	addresses = nil
	test.Tap(refresh)
	require.True(t, start.Disabled())
	s := switchlink.Snapshot{Transport: "USB", Connected: true, Paired: true, Job: switchlink.Job{ID: 1, State: "running", Action: "copy-file"}}
	render := func() {
		tools.snapshot = s
		for _, f := range tools.render {
			f(s)
		}
	}
	render()
	stop := findVisibleButtonByText(t, controls, "Disconnect")
	require.True(t, stop.Disabled())
	requireTabLabelContaining(t, controls, "before disconnecting")
	s.Job.State = "complete"
	render()
	require.False(t, stop.Disabled())
}

func TestConnectionPromptFollowsSession(t *testing.T) {
	useTabTestApp(t)
	old := companionNRO
	companionNRO = []byte("fixture")
	t.Cleanup(func() { companionNRO = old })
	opened := false
	deps := defaultToolsTabDependencies()
	saved := filepath.Join(t.TempDir(), "companion.nro")
	deps.saveFile = func(_, name string, _ []nativeFileFilter, done func(string)) {
		require.Equal(t, switchlink.CompanionFilename, name)
		done(saved)
	}
	live := &switchTools{deps: deps, showConnection: func() { opened = true }}
	panel := live.connectionPrompt(func() {})
	test.Tap(findVisibleButtonByText(t, panel, "Save Companion…"))
	data, err := os.ReadFile(saved)
	require.NoError(t, err)
	require.Equal(t, companionNRO, data)
	render := live.render[0]
	render(switchlink.Snapshot{Transport: "USB"})
	requireTabLabel(t, panel, "Waiting for USB")
	test.Tap(findVisibleButtonByText(t, panel, "Details…"))
	require.True(t, opened)
	render(switchlink.Snapshot{Connected: true})
	require.False(t, panel.Visible())
	render(switchlink.Snapshot{})
	require.True(t, panel.Visible())
	requireTabLabel(t, panel, "Open NXKit Companion on your Switch")
}

func TestSDSelectionLaysOutNewlyVisibleActions(t *testing.T) {
	useTabTestApp(t)
	tools, _, _, pane := newSwitchTools(defaultToolsTabDependencies())
	s := switchlink.Snapshot{Connected: true, Device: switchlink.Device{FileCopy: true, SDFiles: true, SDManage: true},
		Folders: switchlink.FolderListing{Revision: 1, Path: "switch", Entries: []switchlink.SDEntry{{Name: "apps", IsFolder: true}, {Name: "settings.ini"}}}}
	tools.snapshot = s
	for _, render := range tools.render {
		render(s)
	}
	w := test.NewTempWindow(t, pane.region)
	w.Resize(fyne.NewSize(490, 740))
	var b *fileBrowser
	visitTabWidgets(pane.region, func(o fyne.CanvasObject) {
		if list, ok := o.(*browserList); ok {
			b = list.browser
		}
	})
	require.NotNil(t, b)
	check := func(labels ...string) {
		t.Helper()
		var right float32
		for _, label := range labels {
			button := findVisibleButtonByText(t, pane.region, label)
			require.GreaterOrEqual(t, button.Size().Width, button.MinSize().Width, label)
			require.GreaterOrEqual(t, button.Position().X, right, label)
			right = button.Position().X + button.Size().Width
		}
	}
	b.selectIndex(1)
	check("Rename…", "Move…", "Delete file…", "Copy to computer…")
	b.selectIndex(0)
	check("Rename…", "Move…", "Copy to computer…")
	b.selectAll()
	check("Copy to computer…")
	b.selectIndex(1)
	check("Rename…", "Move…", "Delete file…", "Copy to computer…")
}
