package gui

import (
	"fmt"
	"os"
	"path"
	"slices"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/acheronfail/nxkit/lib/switchlink"
)

func (t *switchTools) sdCardPane(deps toolsTabDependencies) *fileToolPane {
	pane := &fileToolPane{
		title: "SD card", description: "Browse files and copy them between your Switch and computer.",
	}
	var path string
	var dropped []string
	batchStatus := toolText("")
	batchStatus.Hide()
	report := func(msg string) {
		setLabel(batchStatus, msg)
		setToolVisible(batchStatus, msg != "")
		if pane.onLayout != nil {
			pane.onLayout()
		}
	}
	var sourceIsFolder bool
	selected := newWrappingPathLabel("")
	feedback, setFeedback := newSwitchFeedback(pane)
	connectionHint := toolText("")
	connectionHint.Importance = widget.LowImportance
	archive := widget.NewCheck("Set archive bit for numbered parts", nil)
	overwrite := widget.NewCheck("Overwrite existing file", nil)
	folder := "switch"
	folderPath := newWrappingPathLabel("/" + folder)
	setFolder := func(path string) {
		folder = path
		overwrite.SetChecked(false)
		setLabel(folderPath, "/"+folder)
		setFeedback("")
	}
	chooseFolder := widget.NewButtonWithIcon("Choose SD folder…", theme.FolderOpenIcon(), func() {
		t.chooseSDFolder(folder, setFolder)
	})
	pick := func(input string) {
		if !t.snapshot.Connected || !t.snapshot.Device.FileCopy || t.snapshot.Job.Active() {
			return
		}
		info, err := os.Stat(input)
		if err != nil {
			setFeedback(err.Error())
			return
		}
		if info.IsDir() && !t.snapshot.Device.FolderCopy {
			setFeedback("Use NXKit Companion 1.15 or newer to copy folders.")
			return
		}
		dropped = nil
		path = input
		sourceIsFolder = info.IsDir()
		archive.SetChecked(false)
		overwrite.SetChecked(false)
		selected.SetText(input)
		setFeedback("")
		t.update()
	}
	choose := widget.NewButtonWithIcon("Choose file…", theme.FileIcon(), func() {
		deps.chooseFile("Choose a file to copy", nil, pick)
	})
	chooseLocalFolder := widget.NewButtonWithIcon("Choose folder…", theme.FolderOpenIcon(), func() {
		deps.chooseFolder("Choose a folder to copy", pick)
	})

	upload := widget.NewButton("Copy file", func() {
		if t.session == nil || path == "" {
			return
		}
		paths := dropped
		if len(paths) == 0 {
			paths = []string{path}
		}
		t.uploadSD(paths, folder, archive.Checked, overwrite.Checked, setFeedback, report)
	})
	upload.Importance = widget.HighImportance
	progress := t.fileFeedback(pane)
	create := widget.NewButtonWithIcon("New folder…", theme.FolderNewIcon(), nil)
	localPicker := container.NewVBox(switchFooter(create, choose, chooseLocalFolder), selected)
	destination := container.NewBorder(nil, nil, widget.NewLabel("Destination"), nil, folderPath)
	uploadActions := container.NewVBox(subtleRule(), switchWorkflowFooter(upload))
	uploadForm := container.NewVBox(subtleRule(), newSectionHeading("Copy to SD card"), destination, chooseFolder,
		localPicker, archive, overwrite, feedback, uploadActions)
	browser := t.sdBrowser(pane, deps, &folder, setFolder, report, create)
	cancelBatch := widget.NewButton("Stop copying", func() {
		if t.batch != nil && t.batch.waiting != 0 {
			t.finishBatch("Copy stopped.")
			t.update()
		}
	})
	controls := switchControlPanel(browser, uploadForm)
	body := container.New(layout.NewCustomPaddedVBoxLayout(panelGap), progress,
		container.NewBorder(nil, nil, nil, cancelBatch, batchStatus), connectionHint, controls)
	pane.toolDropTarget = newToolDropTarget(body, pick)
	pane.onFiles = func(paths []string) {
		if len(paths) == 1 {
			pick(paths[0])
			return
		}
		if len(paths) == 0 || !t.snapshot.Connected || t.snapshot.Job.Active() || !t.snapshot.Device.FileCopy {
			return
		}
		for _, file := range paths {
			info, err := os.Stat(file)
			if err != nil {
				setFeedback(err.Error())
				return
			}
			if info.IsDir() && !t.snapshot.Device.FolderCopy {
				setFeedback("Update NXKit Companion to copy folders.")
				return
			}
		}
		dropped = slices.Clone(paths)
		path = paths[0]
		sourceIsFolder = false
		archive.SetChecked(false)
		overwrite.SetChecked(false)
		selected.SetText(fmt.Sprintf("%d items selected for upload", len(paths)))
		setFeedback("")
		t.update()
	}
	pane.onInvalid = setFeedback
	pane.refresh = t.update
	t.render = append(t.render, func(s switchlink.Snapshot) {
		available := s.Connected && s.Device.FileCopy
		setToolVisible(uploadForm, available)
		setToolVisible(controls, available || s.Connected && s.Device.SDFiles)
		setToolVisible(destination, !s.Device.SDFiles || path != "")
		setToolVisible(cancelBatch, t.batch != nil && t.batch.waiting != 0)
		ready := available && !s.Job.Active() && t.batch == nil
		message := ""
		switch {
		case s.Connected && !available:
			message = "Use NXKit Companion 1.4 or newer to copy files to the SD card."
		case s.Connected && !s.Device.SDFiles:
			message = "Update to NXKit Companion 1.20 or newer to browse, download, and delete SD files."
		}
		layoutChanged := connectionHint.Text != message || browser.Visible() != (s.Connected && s.Device.SDFiles)
		setLabel(connectionHint, message)
		setToolVisible(connectionHint, message != "")
		setToolVisible(browser, s.Connected && s.Device.SDFiles)
		setToolVisible(chooseFolder, !s.Device.SDFiles)
		setSwitchLabelsEnabled(available, selected, folderPath)
		if selected.Visible() != (path != "") {
			setToolVisible(selected, path != "")
			setToolVisible(uploadActions, path != "")
			layoutChanged = true
		}
		setToolEnabled(choose, ready)
		setToolVisible(chooseLocalFolder, deps.chooseFolder != nil && s.Device.FolderCopy)
		setToolEnabled(chooseLocalFolder, ready && s.Device.FolderCopy)
		setToolEnabled(chooseFolder, ready)
		showOverwrite := !s.Device.SDFiles && path != "" && len(dropped) == 0 && !sourceIsFolder && s.Device.FileReplace
		if archive.Visible() != sourceIsFolder || overwrite.Visible() != showOverwrite {
			setToolVisible(archive, sourceIsFolder)
			setToolVisible(overwrite, showOverwrite)
			layoutChanged = true
		}
		if s.Connected && (!s.Device.FileReplace || s.Device.SDFiles) {
			overwrite.SetChecked(false)
		}
		setToolEnabled(archive, ready && s.Device.FolderCopy)
		setToolEnabled(overwrite, ready && s.Device.FileReplace)
		uploadText := "Copy file"
		if len(dropped) > 1 {
			uploadText = fmt.Sprintf("Copy %d items", len(dropped))
		}
		if sourceIsFolder {
			uploadText = "Copy folder"
		}
		if upload.Text != uploadText {
			upload.SetText(uploadText)
		}
		setToolEnabled(upload, ready && path != "" && (!sourceIsFolder || s.Device.FolderCopy))
		if layoutChanged && pane.onLayout != nil {
			pane.onLayout()
		}
	})
	return pane
}

func (t *switchTools) sdBrowser(pane *fileToolPane, deps toolsTabDependencies, folder *string, setFolder func(string), report func(string), create *widget.Button) *fyne.Container {
	var entries []switchlink.SDEntry
	var selected string
	var revision uint64
	var pending bool
	var canSelect bool
	needsListing := true

	status, setStatus := newActivityStatus(toolText(""))
	feedback, setFeedback := newSwitchFeedback(pane)
	load := func(directory string) {
		if t.session == nil {
			return
		}
		if err := t.session.BrowseFolders(directory); err != nil {
			setFeedback(err.Error())
			return
		}
		needsListing = false
		if *folder != directory {
			setFolder(directory)
		}
		setFeedback("")
		t.update()
	}

	files := newFileBrowser(6, func(dir string) { load(strings.TrimPrefix(dir, "/")) })
	files.reload = func() { load(*folder) }
	files.sortBy.SetOptions([]string{"Name ↑", "Name ↓", "Type"})
	download := widget.NewButtonWithIcon("Copy to computer…", theme.DownloadIcon(), func() {
		session, version, name := t.session, revision, selected
		if session != nil && files.multi && (len(files.chosen) > 1 || len(files.chosen) == 1 && files.visible[files.selected].dir) {
			items := files.selection()
			deps.chooseFolder("Choose where to copy the files", func(parent string) {
				if t.session == session && revision == version {
					t.downloadBatch(parent, version, items, report)
				}
			})
			return
		}
		if session == nil || name == "" {
			return
		}
		deps.saveFile("Copy file from the Switch", name, nil, func(destination string) {
			if t.session != session {
				return
			}
			if err := session.DownloadSDFile(version, name, destination); err != nil {
				setFeedback(err.Error())
				return
			}
			setFeedback("")
			t.update()
		})
	})
	remove := widget.NewButtonWithIcon("Delete file…", theme.DeleteIcon(), func() {
		session, version, name := t.session, revision, selected
		if session == nil || name == "" {
			return
		}
		message := "Permanently delete /" + path.Join(*folder, name) + " from the Switch SD card?"
		confirm := dialog.NewConfirm("Delete SD file?", message, func(ok bool) {
			if !ok || t.session != session {
				return
			}
			if err := session.DeleteSDFile(version, name); err != nil {
				setFeedback(err.Error())
				return
			}
			setFeedback("")
			t.update()
		}, mainWindow)
		confirm.SetDismissText("Cancel")
		confirm.SetConfirmText("Delete file")
		confirm.SetConfirmImportance(widget.DangerImportance)
		confirm.Show()
	})
	download.Importance = widget.HighImportance
	remove.Importance = widget.LowImportance
	files.multi = deps.chooseFolder != nil
	rename, move := t.sdEditControls(files, create, &revision, setFeedback)
	files.actions = []*widget.Button{download, rename, move, remove, create}
	fileActions := switchFooter(download, rename, move, remove)
	selectionHint := toolText("Select a file to copy it to your computer or delete it.")
	selectionHint.Importance = widget.LowImportance
	selection := container.NewStack(fileActions, selectionHint)
	updateSelection := func() {
		count := len(files.chosen)
		valid := count > 0
		for i := range files.chosen {
			if files.visible[i].dir && !(files.multi && t.snapshot.Device.SDManage) {
				valid = false
				break
			}
		}
		manage := t.snapshot.Device.SDManage
		setToolVisible(create, manage)
		setToolEnabled(create, manage && canSelect)
		for _, button := range []*widget.Button{rename, move} {
			setToolVisible(button, manage && count == 1)
			setToolEnabled(button, manage && count == 1 && canSelect)
		}
		if manage {
			setLabel(selectionHint, "Select items to copy, rename or move.")
		} else {
			setLabel(selectionHint, "Select a file to copy it to your computer or delete it.")
		}
		setToolVisible(fileActions, valid || manage && count == 1)
		setToolVisible(selectionHint, !valid && len(files.visible) > 0 && canSelect)
		setToolEnabled(download, canSelect && valid)
		setToolVisible(remove, count == 1 && selected != "")
		setToolEnabled(remove, canSelect && count == 1 && selected != "")
	}
	files.onSelect = func(e browserEntry) {
		selected = ""
		if canSelect && e.index >= 0 && !e.dir {
			selected = e.name
			setFeedback("")
		}
		updateSelection()
	}
	files.onOpen = func(browserEntry) {
		if !download.Disabled() {
			download.OnTapped()
		}
	}
	panel := container.NewVBox(status, files.content, feedback, selection)

	t.render = append(t.render, func(s switchlink.Snapshot) {
		available := s.Connected && s.Device.SDFiles
		if !available {
			needsListing = true
		}
		ready := available && !s.Job.Active() && t.batch == nil
		if s.Device.SDManage && len(files.sortBy.Options) == 3 {
			files.sortBy.SetOptions([]string{"Name ↑", "Name ↓", "Type", "Size ↓", "Size ↑", "Modified ↓", "Modified ↑"})
		} else if !s.Device.SDManage && len(files.sortBy.Options) > 3 {
			files.sortBy.SetSelectedIndex(0)
			files.sortBy.SetOptions([]string{"Name ↑", "Name ↓", "Type"})
		}
		if t.batch != nil && t.batch.recursive {
			canSelect = false
			files.setBusy(true)
			updateSelection()
			return
		}
		listing := s.Folders
		if ready && needsListing && t.session != nil {
			if err := t.session.BrowseFolders(*folder); err == nil {
				needsListing = false
				listing = t.session.Snapshot().Folders
			}
		}
		current := available && listing.Revision != 0 && listing.Path == *folder
		canSelect = ready && current && !listing.Pending && listing.Error == ""
		files.setBusy(!ready || listing.Pending)
		var message string
		reading := available && (listing.Pending || !current) && !s.Job.Active()
		switch {
		case reading:
			message = "Reading SD card…"
		case current && listing.Error != "":
			message = listing.Error
		case current && !listing.Pending && len(listing.Entries) == 0:
			message = "This folder is empty."
		}
		if !current {
			listing = switchlink.FolderListing{}
		}
		if listing.Revision != revision || listing.Pending != pending {
			entries, selected = listing.Entries, ""
			revision, pending = listing.Revision, listing.Pending
			rows := make([]browserEntry, len(entries))
			for i, e := range entries {
				rows[i] = browserEntry{name: e.Name, dir: e.IsFolder, size: e.Size, modified: e.Modified}
				if s.Device.SDManage && !e.IsFolder {
					rows[i].detail = formatBytes(e.Size)
				}
			}
			if current && !listing.Pending {
				files.show("/"+*folder, rows)
			} else {
				if files.entries != nil {
					files.remember()
				}
				files.entries = nil
				files.filter()
			}
		}
		setToolVisible(files.frame, current && !listing.Pending && listing.Error == "" && len(files.visible) > 0)
		setToolVisible(files.status, current && !listing.Pending && listing.Error == "" && len(entries) > 0)
		updateSelection()
		if setStatus(message, reading) && pane.onLayout != nil {
			pane.onLayout()
		}
	})
	return panel
}
