package gui

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"os"
	"slices"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/acheronfail/nxkit/lib/switchlink"
)

// Release builds embed the companion. Plain Go builds can run without the Switch SDK.
var companionNRO []byte

type switchTools struct {
	session       *switchlink.Session
	stop          chan struct{}
	render        []func(switchlink.Snapshot)
	snapshot      switchlink.Snapshot
	folderBrowser func(switchlink.Snapshot)
	connectMode   string
	pairAddress   string
	connectionErr string
}

func newSwitchTools(deps toolsTabDependencies) (*switchTools, *fileToolPane, *fileToolPane, *fileToolPane) {
	tools := &switchTools{connectMode: "USB"}
	browse, install, copyFile := tools.browsePane(deps), tools.installPane(deps), tools.copyPane(deps)
	tools.update()
	return tools, browse, install, copyFile
}

func (t *switchTools) update() {
	t.snapshot = switchlink.Snapshot{}
	if t.session != nil {
		t.snapshot = t.session.Snapshot()
	}
	for _, render := range t.render {
		render(t.snapshot)
	}
	if t.folderBrowser != nil {
		t.folderBrowser(t.snapshot)
	}
}

func (t *switchTools) start(connect func() (*switchlink.Session, error), updateUI func(func())) error {
	if t.session != nil {
		return errors.New("disconnect the current Switch session first")
	}
	session, err := connect()
	if err != nil {
		return err
	}
	t.session = session
	t.connectionErr = ""
	stop := make(chan struct{})
	t.stop = stop
	t.update()
	go func() {
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				updateUI(func() {
					if t.session == session {
						t.update()
					}
				})
			}
		}
	}()
	return nil
}

func (t *switchTools) close() {
	if t.session != nil {
		close(t.stop)
		t.session.Close()
		t.session = nil
		t.stop = nil
	}
}

func (t *switchTools) connection(deps toolsTabDependencies, pane *fileToolPane) fyne.CanvasObject {
	addresses, _ := switchlink.LANAddresses()
	address := widget.NewSelect(addresses, nil)
	address.PlaceHolder = "IPv4 address"
	if t.pairAddress == "" && len(addresses) > 0 {
		t.pairAddress = addresses[0]
	}
	statusLabel := toolHeading("")
	status, setStatus := newActivityStatus(statusLabel)
	instructions := toolText("")
	pairing := newPathLabel("")
	code := newPathLabel("")
	code.TextStyle.Bold = true
	code.SizeName = theme.SizeNameSubHeadingText
	startConnection := func(connect func() (*switchlink.Session, error), failure string) {
		if err := t.start(connect, deps.updateUI); err != nil {
			t.connectionErr = failure + " " + err.Error()
			t.update()
		}
	}
	wifi := widget.NewButton("Start Wi-Fi pairing", func() {
		startConnection(func() (*switchlink.Session, error) { return switchlink.Start(address.Selected) },
			"Could not start Wi-Fi pairing.")
	})
	usb := widget.NewButton("Connect USB", func() {
		startConnection(switchlink.StartUSB, "Could not start USB connection.")
	})
	usb.Importance = widget.HighImportance
	wifi.Importance = widget.HighImportance
	mode := widget.NewRadioGroup([]string{"USB", "Wi-Fi"}, func(selected string) {
		if t.connectMode != selected {
			t.connectMode = selected
			t.connectionErr = ""
			t.update()
		}
	})
	mode.Horizontal, mode.Required = true, true
	address.OnChanged = func(ip string) {
		if t.pairAddress != ip {
			t.pairAddress = ip
			t.connectionErr = ""
			t.update()
		}
	}

	stop := widget.NewButton("Disconnect", func() {
		t.close()
		t.update()
	})
	save := widget.NewButton("Save Switch app…", func() {
		deps.saveFile("Save the NXKit Switch app", switchlink.CompanionFilename,
			[]nativeFileFilter{extensionFilter("Homebrew apps", ".nro")}, func(path string) {
				if err := os.WriteFile(path, companionNRO, 0644); err != nil {
					showError(err)
				}
			})
	})
	copyAddress := widget.NewButtonWithIcon("Copy address", theme.ContentCopyIcon(), func() {
		if app := fyne.CurrentApp(); app != nil {
			app.Clipboard().SetContent(t.snapshot.Address)
		}
	})
	copyDiagnostics := widget.NewButton("Copy diagnostics", func() {
		if app := fyne.CurrentApp(); app != nil {
			app.Clipboard().SetContent(t.snapshot.Diagnostics)
		}
	})
	thisAddress := container.NewVBox(newSectionHeading("Manual address"), switchFieldAction(pairing, copyAddress))
	thisCode := container.NewBorder(nil, nil, widget.NewLabel("Pairing code"), nil, code)
	wifiControls := container.NewVBox(
		widget.NewLabel("This computer’s local IP address"),
		container.New(layout.NewCustomPaddedHBoxLayout(controlGap), address, wifi),
		toolText("Use the address on the same network as your Switch."),
	)
	usbControls := container.NewHBox(usb)
	connectionOptions := container.New(layout.NewCustomPaddedVBoxLayout(switchControlRowGap),
		mode, container.NewStack(usbControls, wifiControls))
	controls := container.New(layout.NewCustomPaddedHBoxLayout(controlGap), save, copyDiagnostics)
	header := switchFieldAction(newSectionHeading("Connection"), stop)
	setToolVisible(save, len(companionNRO) > 0)

	render := func(s switchlink.Snapshot) {
		active := s.Transport != ""
		usingWiFi := t.connectMode == "Wi-Fi"
		layoutChanged := connectionOptions.Visible() == active || wifiControls.Visible() != usingWiFi
		setToolVisible(connectionOptions, !active)
		mode.SetSelected(t.connectMode)
		if address.Selected != t.pairAddress {
			address.SetSelected(t.pairAddress)
		}
		setToolVisible(usbControls, !usingWiFi)
		setToolVisible(wifiControls, usingWiFi)
		setToolEnabled(wifi, address.Selected != "")
		setToolVisible(thisAddress, s.Address != "" && !s.Paired)
		setToolVisible(thisCode, s.Transport == "Wi-Fi" && !s.Paired)
		setToolVisible(stop, active)
		setToolEnabled(stop, !s.Connected || !s.Job.Active())
		setToolVisible(copyDiagnostics, s.Diagnostics != "")
		setToolVisible(controls, save.Visible() || s.Diagnostics != "")
		setLabel(pairing, s.Address)
		setLabel(code, s.PairCode)
		message := ""
		importance := widget.MediumImportance
		switch {
		case s.Connected:
			message = "Switch connected over " + s.Transport
			if s.Device.Firmware != "" {
				message += " · Horizon " + s.Device.Firmware
			}
			if s.Device.Mode != "" {
				message += " · " + s.Device.Mode + " mode"
			}
			importance = widget.SuccessImportance
			setLabel(instructions, "")
		case s.Transport == "USB":
			message = s.USBIssue
			if message == "" {
				message = "Waiting for NXKit Companion over USB"
			} else {
				importance = widget.WarningImportance
			}
			setLabel(instructions, "Connect a USB data cable and press Y in NXKit Companion.")
		case s.Paired:
			message = "Waiting for the Switch to respond"
			importance = widget.WarningImportance
			setLabel(instructions, "Keep NXKit Companion open. Start a new session to pair again.")
		case active && s.DiscoveryName != "":
			message = "Discoverable as " + s.DiscoveryName
			setLabel(instructions, "Press A in NXKit Companion. Enter the four-digit code on your first connection.")
		case active:
			message = "Waiting for the Switch to pair"
			setLabel(instructions, "Press X in NXKit Companion and enter the manual address. The four-digit code is needed once.")
		default:
			if usingWiFi && len(addresses) == 0 {
				message = "Connect to a local network to start Wi-Fi pairing."
				importance = widget.WarningImportance
			}
			if len(companionNRO) > 0 {
				setLabel(instructions, "Save the Switch app (.nro) to the switch folder on the SD card, then open it from Homebrew Menu.")
			} else {
				setLabel(instructions, "Build the companion with just companion and place its NRO in the switch folder on the SD card.")
			}
		}
		if !active && t.connectionErr != "" {
			message, importance = t.connectionErr, widget.DangerImportance
		}
		if statusLabel.Importance != importance {
			statusLabel.Importance = importance
			statusLabel.Refresh()
		}
		statusChanged := setStatus(message, active && !s.Connected && s.USBIssue == "")
		setToolVisible(instructions, instructions.Text != "")
		if (layoutChanged || statusChanged) && pane.onLayout != nil {
			pane.onLayout()
		}
	}
	t.render = append(t.render, render)
	render(t.snapshot)
	return switchControlPanel(header, status, instructions,
		connectionOptions, thisCode, thisAddress, controls)
}

func setLabel(label *widget.Label, text string) {
	if label.Text != text {
		label.SetText(text)
	}
}

func setSwitchLabelsEnabled(enabled bool, labels ...*widget.Label) {
	importance := widget.LowImportance
	if enabled {
		importance = widget.MediumImportance
	}
	for _, label := range labels {
		if label.Importance != importance {
			label.Importance = importance
			label.Refresh()
		}
	}
}

func newSwitchTitleImage() *canvas.Image {
	icon := canvas.NewImageFromResource(theme.FileApplicationIcon())
	icon.FillMode = canvas.ImageFillContain
	icon.SetMinSize(fyne.NewSize(40, 40))
	return icon
}

func (t *switchTools) updateTitleImage(icon *canvas.Image, revision uint64, id string) {
	var artwork image.Image
	if t.session != nil {
		artwork = t.session.TitleIcon(revision, id)
	}
	resource := theme.FileApplicationIcon()
	if artwork != nil {
		resource = nil
	}
	if icon.Resource != resource || icon.Image != artwork {
		icon.Image = artwork
		icon.Resource = resource
		icon.Refresh()
	}
}

func (t *switchTools) browsePane(deps toolsTabDependencies) *fileToolPane {
	pane := &fileToolPane{
		title: "Browse installed titles", description: "See base titles, updates, and DLC on the connected Switch.",
	}
	var all, filtered []switchlink.Title
	var revision, artworkRevision uint64
	var selected switchlink.Title
	detailsHeading := toolHeading("")
	details := toolText("")
	updateHint := toolText("Update NXKit Companion to delete installed titles.")
	remove := widget.NewButtonWithIcon("Delete title…", theme.DeleteIcon(), func() {
		title, session, shownRevision := selected, t.session, revision
		if title.ID == "" || session == nil {
			return
		}
		name := title.ID
		if title.Name != "" {
			name = title.Name + " (" + title.ID + ")"
		}
		message := "Delete " + name + " from this Switch? This removes its installed updates and DLC. Your save data will be kept."
		confirm := dialog.NewConfirm("Delete installed title?", message, func(ok bool) {
			if !ok || t.session != session {
				return
			}
			if err := session.DeleteTitle(shownRevision, title.ID); err != nil {
				showError(err)
				return
			}
			t.update()
		}, mainWindow)
		confirm.SetDismissText("Cancel")
		confirm.SetConfirmText("Delete title")
		confirm.SetConfirmImportance(widget.DangerImportance)
		confirm.Show()
	})
	remove.Importance = widget.DangerImportance
	selection := container.NewVBox(switchFieldAction(detailsHeading, remove), updateHint, details)
	selection.Hide()
	refreshSelection := func(s switchlink.Snapshot) {
		visible := selected.ID != "" && s.Connected
		changed := selection.Visible() != visible
		setToolVisible(selection, visible)
		setToolVisible(updateHint, !s.Device.Deletion)
		setToolVisible(remove, s.Device.Deletion)
		setToolEnabled(remove, visible && s.Device.Deletion && len(selected.Contents) != 0 && !s.CatalogPending && !s.Job.Active())
		if changed && pane.onLayout != nil {
			pane.onLayout()
		}
	}
	list := widget.NewList(
		func() int { return len(filtered) },
		func() fyne.CanvasObject {
			icon := newSwitchTitleImage()
			label := newPathLabel("")
			label.Selectable = false
			return container.New(layout.NewBorderLayout(nil, nil, icon, nil), icon, label)
		},
		func(id widget.ListItemID, item fyne.CanvasObject) {
			title := filtered[id]
			label := title.ID
			if title.Name != "" {
				label = title.Name + "  ·  " + label
			}
			row := item.(*fyne.Container)
			setLabel(row.Objects[1].(*widget.Label), label)
			t.updateTitleImage(row.Objects[0].(*canvas.Image), revision, title.ID)
		},
	)
	list.OnSelected = func(id widget.ListItemID) {
		title := filtered[id]
		selected = title
		heading := title.ID
		if title.Name != "" {
			heading = title.Name + " · " + heading
		}
		if title.Version != "" {
			heading += " · " + title.Version
		}
		setLabel(detailsHeading, heading)
		lines := make([]string, 0, len(title.Contents))
		for _, record := range title.Contents {
			lines = append(lines, fmt.Sprintf("%s · %s · %s · v%d",
				record.Kind, record.Storage, record.ID, record.Version))
		}
		details.SetText(strings.Join(lines, "\n"))
		refreshSelection(t.snapshot)
	}
	list.OnUnselected = func(widget.ListItemID) {
		selected = switchlink.Title{}
		refreshSelection(t.snapshot)
	}

	search := widget.NewEntry()
	search.SetPlaceHolder("Search name or title ID")
	filter := func(query string) {
		list.UnselectAll()
		needle := strings.ToLower(strings.TrimSpace(query))
		filtered = filtered[:0]
		for _, title := range all {
			if strings.Contains(strings.ToLower(title.Name), needle) || strings.Contains(title.ID, needle) {
				filtered = append(filtered, title)
			}
		}
		list.Refresh()
		list.ScrollToTop()
	}
	search.OnChanged = filter
	refresh := widget.NewButtonWithIcon("Refresh", theme.ViewRefreshIcon(), func() {
		if t.session != nil {
			t.session.RefreshCatalog()
			t.update()
		}
	})
	catalogStatus := toolText("")
	catalog, setCatalog := newActivityStatus(catalogStatus)
	listSpace := canvas.NewRectangle(color.Transparent)
	listSpace.SetMinSize(fyne.NewSize(1, 220))
	listBody := container.NewStack(listSpace, list)
	browser := switchControlPanel(
		switchFieldAction(search, refresh), catalog, listBody, selection,
	)
	deletionStatus := toolHeading("")
	deletionProgress, setDeletionProgress := newActivityStatus(deletionStatus)
	feedback := t.addJobFeedback(pane, func(action string) bool { return action == "delete" },
		switchControlPanel(deletionProgress), func(s switchlink.Snapshot) {
			if s.Job.ID == 0 {
				setDeletionProgress("", false)
				return
			}
			_, _, deletionStatus.Importance = switchJobState(s.Job, s.Connected)
			message := "Deleting " + s.Job.Name + "…"
			if !s.Connected {
				message = "Waiting for the Switch to confirm deletion…"
			}
			if setDeletionProgress(message, s.Connected) && pane.onLayout != nil {
				pane.onLayout()
			}
		})
	body := container.New(layout.NewCustomPaddedVBoxLayout(panelGap), feedback, t.connection(deps, pane), browser)
	pane.toolDropTarget = newToolDropTarget(body, nil)
	pane.refresh = func() { t.update() }
	t.render = append(t.render, func(s switchlink.Snapshot) {
		setToolEnabled(search, s.Connected)
		setToolEnabled(refresh, s.Connected && !s.CatalogPending && !s.Job.Active())
		if revision != s.CatalogRevision {
			revision, all = s.CatalogRevision, slices.Clone(s.Titles)
			slices.SortStableFunc(all, func(a, b switchlink.Title) int {
				return strings.Compare(strings.ToLower(a.Name+a.ID), strings.ToLower(b.Name+b.ID))
			})
			filter(search.Text)
		} else if artworkRevision != s.ArtworkRevision {
			list.Refresh()
		}
		artworkRevision = s.ArtworkRevision
		message := fmt.Sprintf("%d installed titles", len(all))
		if !s.Connected {
			message = "Connect a Switch to browse installed titles."
			list.UnselectAll()
		} else if s.CatalogPending {
			message = "Reading installed titles…"
			if s.Job.Active() {
				message = "Catalog refresh will run after the current operation."
			}
		} else if s.CatalogWarning != "" {
			message += " · " + s.CatalogWarning
		}
		layoutChanged := setCatalog(message, s.Connected && s.CatalogPending && !s.Job.Active())
		setSwitchLabelsEnabled(s.Connected, catalogStatus)
		setToolVisible(listBody, s.Connected && revision != 0)
		refreshSelection(s)
		if layoutChanged && pane.onLayout != nil {
			pane.onLayout()
		}
	})
	return pane
}

func (t *switchTools) installPane(deps toolsTabDependencies) *fileToolPane {
	pane := &fileToolPane{
		title: "Install titles", description: "Stream NSP, NSZ, XCI, and XCZ packages to the connected Switch.",
	}
	var path string
	selected := newPathLabel("No package selected")
	feedback, setFeedback := newSwitchFeedback(pane)
	connectionHint := toolText("Connect a Switch to install titles.")
	connectionHint.Importance = widget.LowImportance
	inspectionHint, setInspectionHint := newActivityStatus(toolText(""))
	target := "sd"
	selectTarget := func(value string) { target = value; t.update() }
	sd := newSwitchDestination("SD card", func() { selectTarget("sd") })
	internal := newSwitchDestination("Internal storage", func() { selectTarget("nand") })

	pick := func(input string) {
		if t.snapshot.Job.Active() {
			setFeedback("Wait for the current Switch job to finish before choosing a package.")
			return
		}
		if t.snapshot.Connected && t.snapshot.Device.Storage && t.session != nil {
			if err := t.session.InspectPackage(input); err != nil {
				setFeedback(err.Error())
				return
			}
		} else {
			pkg, err := switchlink.OpenPackage(input)
			if err != nil {
				setFeedback(err.Error())
				return
			}
			pkg.Close()
		}
		path = input
		selected.SetText(input)
		setFeedback("")
		t.update()
	}
	choose := widget.NewButtonWithIcon("Choose package…", theme.FileIcon(), func() {
		extensions := append(slices.Clone(switchlink.Extensions), ".00")
		deps.chooseFile("Choose a Switch package", []nativeFileFilter{extensionFilter("Switch packages", extensions...)}, pick)
	})
	run := widget.NewButton("Install", func() {
		if t.session == nil || path == "" {
			return
		}
		if err := t.session.Install(path, target); err != nil {
			setFeedback(err.Error())
			return
		}
		setFeedback("")
		t.update()
	})
	run.Importance = widget.HighImportance
	progress := t.jobFeedback(pane, false)
	packageForm := switchControlPanel(
		connectionHint,
		switchPickerRow(choose, selected),
		newSectionHeading("Destination"), container.NewGridWithColumns(2,
			container.New(layout.NewCustomPaddedLayout(0, 0, 0, controlGap-theme.Padding()), sd.content()), internal.content()),
		inspectionHint, feedback, widget.NewSeparator(), switchWorkflowFooter(run),
	)
	body := container.New(layout.NewCustomPaddedVBoxLayout(panelGap), progress, t.connection(deps, pane), packageForm)
	pane.toolDropTarget = newToolDropTarget(body, pick)
	pane.onInvalid = setFeedback
	pane.refresh = func() { t.update() }
	t.render = append(t.render, func(s switchlink.Snapshot) {
		ready := s.Connected && !s.Job.Active()
		setToolVisible(connectionHint, !s.Connected)
		setSwitchLabelsEnabled(s.Connected, selected)
		setToolEnabled(choose, ready)
		inspection := s.Inspection
		message := ""
		if ready && path != "" && s.Device.Storage && inspection.Revision == 0 && t.session != nil {
			if err := t.session.InspectPackage(path); err != nil {
				path = ""
				setLabel(selected, "No package selected")
				setFeedback(err.Error())
			} else {
				inspection.Pending = true
			}
		}
		if s.Connected {
			switch {
			case !s.Device.Storage:
				message = "Update the companion to check free space before installing."
			case inspection.Pending:
				message = "Checking how much space this package needs…"
			case inspection.Warning != "" && path != "":
				message = inspection.Warning + ". The Switch will check space during installation."
			}
		}
		if setInspectionHint(message, s.Connected && s.Device.Storage && inspection.Pending) && pane.onLayout != nil {
			pane.onLayout()
		}
		sd.render(s.Storage.SD, inspection.SD, target == "sd", ready, s.Connected)
		internal.render(s.Storage.Internal, inspection.Internal, target == "nand", ready, s.Connected)
		selectedSpace, selectedEstimate := s.Storage.SD, inspection.SD
		if target == "nand" {
			selectedSpace, selectedEstimate = s.Storage.Internal, inspection.Internal
		}
		setToolEnabled(run, ready && path != "" && !inspection.Pending && estimatedSpaceShortfall(selectedSpace, selectedEstimate) == 0)
	})
	return pane
}

func (t *switchTools) copyPane(deps toolsTabDependencies) *fileToolPane {
	pane := &fileToolPane{
		title: "Send files", description: "Copy a file or folder to the Switch SD card or update NXKit Companion.",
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
	chooseFolder := widget.NewButtonWithIcon("Choose SD folder…", theme.FolderOpenIcon(), func() {
		t.chooseSDFolder(folder, func(path string) {
			folder = path
			overwrite.SetChecked(false)
			setLabel(folderPath, "/"+folder)
			setFeedback("")
		})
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
			setFeedback("Use NXKit Companion 1.15 or newer to send folders.")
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
		deps.chooseFile("Choose a file to send", nil, pick)
	})
	chooseLocalFolder := widget.NewButtonWithIcon("Choose folder…", theme.FolderOpenIcon(), func() {
		deps.chooseFolder("Choose a folder to send", pick)
	})
	setToolVisible(chooseLocalFolder, deps.chooseFolder != nil)
	send := widget.NewButton("Send file", func() {
		if t.session == nil || path == "" {
			return
		}
		var err error
		if sourceIsFolder {
			err = t.session.CopyFolder(path, folder, archive.Checked)
		} else if overwrite.Checked {
			err = t.session.ReplaceFile(path, folder)
		} else {
			err = t.session.CopyFile(path, folder)
		}
		if err != nil {
			setFeedback(err.Error())
			return
		}
		setFeedback("")
		t.update()
	})
	send.Importance = widget.HighImportance
	nro := companionNRO
	update := widget.NewButton("Update companion", func() {
		if t.session == nil {
			return
		}
		if err := t.session.UpdateCompanionData(nro); err != nil {
			setFeedback(err.Error())
			return
		}
		setFeedback("")
		t.update()
	})
	setToolVisible(update, len(nro) > 0)
	progress := t.jobFeedback(pane, true)
	localPicker := container.NewBorder(nil, nil, container.NewHBox(choose, chooseLocalFolder), nil, selected)
	form := switchControlPanel(connectionHint, localPicker, archive, overwrite,
		switchPickerRow(chooseFolder, folderPath), feedback, widget.NewSeparator(), switchWorkflowFooter(send, update),
	)
	body := container.New(layout.NewCustomPaddedVBoxLayout(panelGap), progress, t.connection(deps, pane), form)
	pane.toolDropTarget = newToolDropTarget(body, pick)
	pane.onInvalid = setFeedback
	pane.refresh = t.update
	t.render = append(t.render, func(s switchlink.Snapshot) {
		available := s.Connected && s.Device.FileCopy
		ready := available && !s.Job.Active()
		message := ""
		if !s.Connected {
			message = "Connect a Switch to send files."
		} else if !available {
			message = "Use NXKit Companion 1.4 or newer to send files."
		} else if !s.Device.FolderCopy {
			message = "Use NXKit Companion 1.15 or newer to send folders."
		}
		setLabel(connectionHint, message)
		setToolVisible(connectionHint, message != "")
		setSwitchLabelsEnabled(available, selected, folderPath)
		setToolEnabled(choose, ready)
		setToolEnabled(chooseLocalFolder, ready && s.Device.FolderCopy)
		setToolEnabled(chooseFolder, ready)
		showOverwrite := path != "" && !sourceIsFolder && s.Device.FileReplace
		if archive.Visible() != sourceIsFolder || overwrite.Visible() != showOverwrite {
			setToolVisible(archive, sourceIsFolder)
			setToolVisible(overwrite, showOverwrite)
			form.Refresh()
			if pane.onLayout != nil {
				pane.onLayout()
			}
		}
		if s.Connected && !s.Device.FileReplace {
			overwrite.SetChecked(false)
		}
		setToolEnabled(archive, ready && s.Device.FolderCopy)
		setToolEnabled(overwrite, ready && s.Device.FileReplace)
		sendText := "Send file"
		if sourceIsFolder {
			sendText = "Send folder"
		}
		if send.Text != sendText {
			send.SetText(sendText)
		}
		setToolEnabled(send, ready && path != "" && (!sourceIsFolder || s.Device.FolderCopy))
		setToolEnabled(update, ready && len(nro) > 0)
	})
	return pane
}
