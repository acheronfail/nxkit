package gui

import (
	"image/color"
	"os"
	"path"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/acheronfail/nxkit/lib/switchlink"
)

func (t *switchTools) sdCardPane(deps toolsTabDependencies) *fileToolPane {
	pane := &fileToolPane{
		title: "SD Card", description: "Browse the Switch SD card, copy files, and delete files.",
	}
	var path string
	var sourceIsFolder bool
	selected := newPathLabel("No file or folder selected")
	feedback, setFeedback := newSwitchFeedback(pane)
	connectionHint := toolText("")
	connectionHint.Importance = widget.LowImportance
	archive := widget.NewCheck("Set archive bit for numbered parts", nil)
	overwrite := widget.NewCheck("Overwrite existing file", nil)
	folder := "switch"
	folderPath := newPathLabel("/" + folder)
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
	setToolVisible(chooseLocalFolder, deps.chooseFolder != nil)
	upload := widget.NewButton("Copy file", func() {
		if t.session == nil || path == "" {
			return
		}
		var err error
		destination := "/" + folder
		if sourceIsFolder {
			err = t.session.CopyFolder(path, destination, archive.Checked)
		} else if overwrite.Checked {
			err = t.session.ReplaceFile(path, destination)
		} else {
			err = t.session.CopyFile(path, destination)
		}
		if err != nil {
			setFeedback(err.Error())
			return
		}
		setFeedback("")
		t.update()
	})
	upload.Importance = widget.HighImportance
	nro := companionNRO
	update := widget.NewButton("Update companion", func() {
		if t.session == nil {
			return
		}
		if err := t.session.UpdateCompanionData(nro); err != nil {
			showError(err)
			return
		}
		setFeedback("")
		t.update()
	})
	setToolVisible(update, len(nro) > 0)
	progress := t.jobFeedback(pane, true)
	localPicker := container.NewBorder(nil, nil, container.NewHBox(choose, chooseLocalFolder), nil, selected)
	destination := container.NewBorder(nil, nil, widget.NewLabel("Destination"), nil, folderPath)
	uploadForm := switchControlPanel(newSectionHeading("Copy to SD card"), destination, chooseFolder,
		localPicker, archive, overwrite, feedback, widget.NewSeparator(), switchWorkflowFooter(upload))
	browser := t.sdBrowser(pane, deps, &folder, setFolder)
	body := container.New(layout.NewCustomPaddedVBoxLayout(panelGap), progress, t.connection(deps, pane, update),
		connectionHint, browser, uploadForm)
	pane.toolDropTarget = newToolDropTarget(body, pick)
	pane.onInvalid = setFeedback
	pane.refresh = t.update
	t.render = append(t.render, func(s switchlink.Snapshot) {
		available := s.Connected && s.Device.FileCopy
		ready := available && !s.Job.Active()
		message := ""
		switch {
		case !s.Connected:
			message = "Connect a Switch to access its SD card."
		case !available:
			message = "Use NXKit Companion 1.4 or newer to copy files to the SD card."
		case !s.Device.SDFiles:
			message = "Update to NXKit Companion 1.20 or newer to browse, download, and delete SD files."
		}
		layoutChanged := connectionHint.Text != message || browser.Visible() != (s.Connected && s.Device.SDFiles)
		setLabel(connectionHint, message)
		setToolVisible(connectionHint, message != "")
		setToolVisible(browser, s.Connected && s.Device.SDFiles)
		setToolVisible(chooseFolder, !s.Device.SDFiles)
		setSwitchLabelsEnabled(available, selected, folderPath)
		setToolEnabled(choose, ready)
		setToolEnabled(chooseLocalFolder, ready && s.Device.FolderCopy)
		setToolEnabled(chooseFolder, ready)
		showOverwrite := path != "" && !sourceIsFolder && s.Device.FileReplace
		if archive.Visible() != sourceIsFolder || overwrite.Visible() != showOverwrite {
			setToolVisible(archive, sourceIsFolder)
			setToolVisible(overwrite, showOverwrite)
			layoutChanged = true
		}
		if s.Connected && !s.Device.FileReplace {
			overwrite.SetChecked(false)
		}
		setToolEnabled(archive, ready && s.Device.FolderCopy)
		setToolEnabled(overwrite, ready && s.Device.FileReplace)
		uploadText := "Copy file"
		if sourceIsFolder {
			uploadText = "Copy folder"
		}
		if upload.Text != uploadText {
			upload.SetText(uploadText)
		}
		setToolEnabled(upload, ready && path != "" && (!sourceIsFolder || s.Device.FolderCopy))
		setToolEnabled(update, ready && len(nro) > 0)
		if layoutChanged && pane.onLayout != nil {
			pane.onLayout()
		}
	})
	return pane
}

func (t *switchTools) sdBrowser(pane *fileToolPane, deps toolsTabDependencies, folder *string, setFolder func(string)) *fyne.Container {
	var entries []switchlink.SDEntry
	var selected string
	var revision uint64
	var pending bool
	var canSelect bool
	needsListing := true
	location := newPathLabel("")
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

	list := widget.NewList(func() int { return len(entries) }, func() fyne.CanvasObject {
		label := newPathLabel("")
		label.Selectable = false
		return container.NewBorder(nil, nil, widget.NewIcon(theme.FileIcon()), nil, label)
	}, func(id widget.ListItemID, object fyne.CanvasObject) {
		row := object.(*fyne.Container)
		entry := entries[id]
		icon := theme.FileIcon()
		if entry.IsFolder {
			icon = theme.FolderIcon()
		}
		row.Objects[1].(*widget.Icon).SetResource(icon)
		setLabel(row.Objects[0].(*widget.Label), entry.Name)
	})

	download := widget.NewButtonWithIcon("Copy to computer…", theme.DownloadIcon(), func() {
		session, version, name := t.session, revision, selected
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
	remove.Importance = widget.DangerImportance
	updateSelection := func() {
		setToolEnabled(download, canSelect && selected != "")
		setToolEnabled(remove, canSelect && selected != "")
	}
	list.OnSelected = func(id widget.ListItemID) {
		if id < 0 || id >= len(entries) {
			return
		}
		entry := entries[id]
		if !canSelect {
			list.Unselect(id)
			return
		}
		selected = ""
		setFeedback("")
		if entry.IsFolder {
			list.Unselect(id)
			load(path.Join(*folder, entry.Name))
		} else {
			selected = entry.Name
		}
		updateSelection()
	}
	list.OnUnselected = func(widget.ListItemID) {
		selected = ""
		updateSelection()
	}

	up := widget.NewButtonWithIcon("Up", theme.NavigateBackIcon(), func() {
		parent := path.Dir(*folder)
		if parent == "." {
			parent = ""
		}
		load(parent)
	})
	refresh := widget.NewButtonWithIcon("Refresh", theme.ViewRefreshIcon(), func() { load(*folder) })
	enter := widget.NewButton("Enter path…", func() {
		session := t.session
		enterSDFolder(*folder, func(directory string) {
			if t.session == session {
				load(directory)
			}
		})
	})
	space := canvas.NewRectangle(color.Transparent)
	space.SetMinSize(fyne.NewSize(1, 162))
	navigation := container.NewHBox(up, refresh, enter)
	panel := switchControlPanel(switchFieldAction(newSectionHeading("SD card contents"), navigation),
		location, status, container.NewStack(space, list), feedback, switchFooter(download, remove))

	t.render = append(t.render, func(s switchlink.Snapshot) {
		available := s.Connected && s.Device.SDFiles
		if !available {
			needsListing = true
		}
		ready := available && !s.Job.Active()
		listing := s.Folders
		if ready && needsListing && t.session != nil {
			if err := t.session.BrowseFolders(*folder); err == nil {
				needsListing = false
				listing = t.session.Snapshot().Folders
			}
		}
		current := available && listing.Revision != 0 && listing.Path == *folder
		canSelect = ready && current && !listing.Pending && listing.Error == ""
		setLabel(location, "/"+*folder)
		setToolEnabled(up, ready && *folder != "")
		setToolEnabled(refresh, ready)
		setToolEnabled(enter, ready)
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
			list.UnselectAll()
			list.Refresh()
			list.ScrollToTop()
		}
		updateSelection()
		if setStatus(message, reading) && pane.onLayout != nil {
			pane.onLayout()
		}
	})
	return panel
}
