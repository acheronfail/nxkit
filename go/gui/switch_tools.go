package gui

import (
	"errors"
	"fmt"
	"image/color"
	"os"
	"slices"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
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
	status, instructions := toolText(""), toolText("")
	pairing := newPathLabel("")
	code := newPathLabel("")
	code.TextStyle.Bold = true
	code.SizeName = theme.SizeNameSubHeadingText
	wifi := widget.NewButton("Start Wi-Fi pairing", func() {
		connect := func() (*switchlink.Session, error) { return switchlink.Start(address.Selected) }
		if err := t.start(connect, deps.updateUI); err != nil {
			status.SetText("Could not start Wi-Fi pairing. " + err.Error())
		}
	})
	usb := widget.NewButton("Connect USB", func() {
		if err := t.start(switchlink.StartUSB, deps.updateUI); err != nil {
			status.SetText("Could not start USB connection. " + err.Error())
		}
	})
	usb.Importance = widget.HighImportance
	wifi.Importance = widget.HighImportance
	mode := widget.NewRadioGroup([]string{"USB", "Wi-Fi"}, func(selected string) {
		if t.connectMode != selected {
			t.connectMode = selected
			t.update()
		}
	})
	mode.Horizontal, mode.Required = true, true
	address.OnChanged = func(ip string) {
		if t.pairAddress != ip {
			t.pairAddress = ip
			t.update()
		}
	}

	stop := widget.NewButton("Disconnect", func() {
		t.close()
		t.update()
	})
	save := widget.NewButton("Save Switch app…", func() {
		deps.saveFile("Save the NXKit Switch app", "nxkit-companion.nro",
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
		switch {
		case s.Connected:
			setLabel(status, fmt.Sprintf("Switch connected over %s · Horizon %s · %s mode", s.Transport, s.Device.Firmware, s.Device.Mode))
			setLabel(instructions, "")
		case s.Transport == "USB":
			message := s.USBIssue
			if message == "" {
				message = "Waiting for NXKit Companion over USB"
			}
			setLabel(status, message)
			setLabel(instructions, "Connect a USB data cable and press Y in NXKit Companion.")
		case s.Paired:
			setLabel(status, "Waiting for the Switch to respond")
			setLabel(instructions, "Keep NXKit Companion open. Start a new session to pair again.")
		case active && s.DiscoveryName != "":
			setLabel(status, "Discoverable as "+s.DiscoveryName)
			setLabel(instructions, "Press A in NXKit Companion. Enter the four-digit code on your first connection.")
		case active:
			setLabel(status, "Waiting for the Switch to pair")
			setLabel(instructions, "Press X in NXKit Companion and enter the manual address. The four-digit code is needed once.")
		case len(addresses) == 0:
			setLabel(status, "USB is available. Connect to a local network for Wi-Fi pairing.")
			setLabel(instructions, "")
		default:
			setLabel(status, "Connect directly over USB or pair over your local network.")
			if len(companionNRO) > 0 {
				setLabel(instructions, "Save the Switch app (.nro) to the switch folder on the SD card, then open it from Homebrew Menu.")
			} else {
				setLabel(instructions, "Build the companion with just companion and place its NRO in the switch folder on the SD card.")
			}
		}
		setToolVisible(instructions, instructions.Text != "")
		if layoutChanged && pane.onLayout != nil {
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

func (t *switchTools) browsePane(deps toolsTabDependencies) *fileToolPane {
	pane := &fileToolPane{
		title: "Browse installed titles", description: "See base titles, updates, and DLC on the connected Switch.",
	}
	var all, filtered []switchlink.Title
	var revision uint64
	details := toolText("")
	details.Hide()
	list := widget.NewList(
		func() int { return len(filtered) },
		func() fyne.CanvasObject { return newPathLabel("") },
		func(id widget.ListItemID, item fyne.CanvasObject) {
			title := filtered[id]
			label := title.ID
			if title.Name != "" {
				label = title.Name + "  ·  " + label
			}
			item.(*widget.Label).SetText(label)
		},
	)
	list.OnSelected = func(id widget.ListItemID) {
		title := filtered[id]
		heading := title.ID
		if title.Name != "" {
			heading = title.Name + " · " + heading
		}
		if title.Version != "" {
			heading += " · " + title.Version
		}
		lines := []string{heading}
		for _, record := range title.Contents {
			lines = append(lines, fmt.Sprintf("%s · %s · %s · v%d",
				record.Kind, record.Storage, record.ID, record.Version))
		}
		details.SetText(strings.Join(lines, "\n"))
		details.Show()
	}
	list.OnUnselected = func(widget.ListItemID) { details.Hide() }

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
	listSpace := canvas.NewRectangle(color.Transparent)
	listSpace.SetMinSize(fyne.NewSize(1, 220))
	listBody := container.NewStack(listSpace, list)
	browser := switchControlPanel(
		switchFieldAction(search, refresh), catalogStatus, listBody, details,
	)
	body := container.New(layout.NewCustomPaddedVBoxLayout(panelGap), t.connection(deps, pane), browser)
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
		}
		message := fmt.Sprintf("%d installed titles", len(all))
		if !s.Connected {
			message = "Connect a Switch to browse installed titles."
			if details.Visible() {
				list.UnselectAll()
			}
		} else if s.CatalogPending {
			message = "Reading installed titles…"
			if s.Job.Active() {
				message = "Catalog refresh will run after installation."
			}
		} else if s.CatalogWarning != "" {
			message += " · " + s.CatalogWarning
		}
		setLabel(catalogStatus, message)
		setSwitchLabelsEnabled(s.Connected, catalogStatus)
		setToolVisible(listBody, s.Connected && revision != 0)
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
	inspectionHint := toolText("")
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
	body := container.New(layout.NewCustomPaddedVBoxLayout(panelGap), t.connection(deps, pane), progress, packageForm)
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
		setLabel(inspectionHint, message)
		setToolVisible(inspectionHint, message != "")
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
		title: "Send files", description: "Copy a file to the Switch SD card or update NXKit Companion.",
	}
	var path string
	selected := newPathLabel("No file selected")
	feedback, setFeedback := newSwitchFeedback(pane)
	connectionHint := toolText("")
	connectionHint.Importance = widget.LowImportance
	folder := "switch"
	folderPath := newPathLabel("/" + folder)
	chooseFolder := widget.NewButtonWithIcon("Choose SD folder…", theme.FolderOpenIcon(), func() {
		t.chooseSDFolder(folder, func(path string) {
			folder = path
			setLabel(folderPath, "/"+folder)
			setFeedback("")
		})
	})
	pick := func(input string) {
		if !t.snapshot.Connected || !t.snapshot.Device.FileCopy || t.snapshot.Job.Active() {
			return
		}
		path = input
		selected.SetText(input)
		setFeedback("")
		t.update()
	}
	choose := widget.NewButtonWithIcon("Choose file…", theme.FileIcon(), func() {
		deps.chooseFile("Choose a file to send", nil, pick)
	})
	send := widget.NewButton("Send file", func() {
		if t.session == nil || path == "" {
			return
		}
		if err := t.session.CopyFile(path, folder); err != nil {
			setFeedback(err.Error())
			return
		}
		setFeedback("")
		t.update()
	})
	send.Importance = widget.HighImportance
	update := widget.NewButton("Update companion…", func() {
		deps.chooseFile("Choose an updated NXKit Companion NRO",
			[]nativeFileFilter{extensionFilter("Homebrew apps", ".nro")}, func(path string) {
				if t.session == nil || !t.snapshot.Connected {
					return
				}
				if err := t.session.UpdateCompanion(path); err != nil {
					setFeedback(err.Error())
					return
				}
				setFeedback("")
				t.update()
			})
	})
	progress := t.jobFeedback(pane, true)
	form := switchControlPanel(connectionHint, switchPickerRow(choose, selected),
		switchPickerRow(chooseFolder, folderPath), feedback, widget.NewSeparator(), switchWorkflowFooter(send, update),
	)
	body := container.New(layout.NewCustomPaddedVBoxLayout(panelGap), t.connection(deps, pane), progress, form)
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
		}
		setLabel(connectionHint, message)
		setToolVisible(connectionHint, message != "")
		setSwitchLabelsEnabled(available, selected, folderPath)
		setToolEnabled(choose, ready)
		setToolEnabled(chooseFolder, ready)
		setToolEnabled(send, ready && path != "")
		setToolEnabled(update, ready)
	})
	return pane
}
