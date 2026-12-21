package gui

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"runtime"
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
	"github.com/acheronfail/nxkit/lib/keys"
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
	usbHelpShown  bool
}

func newSwitchTools(deps toolsTabDependencies) (*switchTools, *fileToolPane, *fileToolPane, *fileToolPane) {
	tools := &switchTools{connectMode: "USB"}
	tools.render = append(tools.render, tools.jobPrompt())
	browse, install, sdCard := tools.browsePane(deps), tools.installPane(deps), tools.sdCardPane(deps)
	if runtime.GOOS == "linux" {
		tools.render = append(tools.render, tools.checkUSBAccess)
	}
	tools.update()
	return tools, browse, install, sdCard
}

const usbAccessCommands = `sudo tee /etc/udev/rules.d/70-nxkit-companion.rules >/dev/null <<'EOF'
SUBSYSTEM=="usb", ENV{DEVTYPE}=="usb_device", ATTR{idVendor}=="057e", ATTR{idProduct}=="3000", TAG+="uaccess"
EOF
sudo udevadm control --reload-rules`

func (t *switchTools) checkUSBAccess(s switchlink.Snapshot) {
	if s.Transport != "USB" {
		t.usbHelpShown = false
	} else if s.USBAccessDenied && !t.usbHelpShown {
		t.usbHelpShown = true
		showUSBAccessHelp()
	}
}

func showUSBAccessHelp() {
	commands := widget.NewLabel(usbAccessCommands)
	commands.TextStyle.Monospace = true
	commands.Wrapping = fyne.TextWrapBreak
	copyCommands := widget.NewButtonWithIcon("Copy commands", theme.ContentCopyIcon(), func() {
		fyne.CurrentApp().Clipboard().SetContent(usbAccessCommands)
	})
	body := container.NewVBox(
		toolText("Linux denied access to the Switch (057e:3000). On desktops with systemd-logind, run these commands once in a terminal to grant the active local user USB access."),
		commands, copyCommands,
		toolText("Unplug and reconnect the Switch with USB mode active in NXKit Companion. NXKit retries automatically."),
	)
	help := dialog.NewCustom("USB permission denied", "Close", container.NewVScroll(body), mainWindow)
	size := mainWindow.Canvas().Size()
	help.Resize(fyne.NewSize(min(600, size.Width-12), min(440, size.Height-12)))
	help.Show()
}

func (t *switchTools) update() {
	t.snapshot = switchlink.Snapshot{}
	if t.session != nil {
		t.snapshot = t.session.Snapshot()
		if t.snapshot.Closed {
			t.close()
			t.snapshot = switchlink.Snapshot{}
		}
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

func (t *switchTools) connection(deps toolsTabDependencies, pane *fileToolPane, actions ...fyne.CanvasObject) fyne.CanvasObject {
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
	usbHelp := widget.NewButton("USB permissions…", showUSBAccessHelp)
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
	controls := container.New(layout.NewCustomPaddedHBoxLayout(controlGap), append([]fyne.CanvasObject{save, copyDiagnostics}, actions...)...)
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
		setToolVisible(usbHelp, runtime.GOOS == "linux" && s.USBAccessDenied)
		setToolVisible(copyDiagnostics, s.Diagnostics != "")
		setToolVisible(controls, slices.ContainsFunc(controls.Objects, func(action fyne.CanvasObject) bool { return action.Visible() }))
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
			if runtime.GOOS == "linux" && s.USBAccessDenied {
				setLabel(instructions, "Check Linux USB permissions. NXKit will keep trying to connect.")
			} else {
				setLabel(instructions, "Connect a USB data cable and press Y in NXKit Companion.")
			}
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
	return switchControlPanel(header, status, instructions, usbHelp,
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

func rollbackDestination(plan switchlink.UpdateRollback) string {
	if plan.Keep.Kind == "Base" {
		return fmt.Sprintf("Removing v%d returns to the base game (v%d). No older update is installed.", plan.Remove.Version, plan.Keep.Version)
	}
	return fmt.Sprintf("Removing v%d returns to update v%d on %s.", plan.Remove.Version, plan.Keep.Version, plan.Keep.Storage)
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
	rollbackHint := toolText("")
	rollback := widget.NewButton("Remove update…", func() {
		title, session, shownRevision := selected, t.session, revision
		plan, ok := title.RollbackPlan()
		if !ok || session == nil {
			return
		}
		name := title.ID
		if title.Name != "" {
			name = title.Name + " (" + title.ID + ")"
		}
		message := fmt.Sprintf("%s\n\n%s\n\nNXKit keeps the base game, DLC and saves. Back up your saves first. Older versions may not read newer saves.",
			name, rollbackDestination(plan))
		confirm := dialog.NewConfirm("Remove game update?", message, func(ok bool) {
			if !ok || session != t.session {
				return
			}
			if err := session.RollbackUpdate(shownRevision, title.ID, plan); err != nil {
				showError(err)
				return
			}
			t.update()
		}, mainWindow)
		confirm.SetDismissText("Cancel")
		confirm.SetConfirmText(fmt.Sprintf("Remove v%d", plan.Remove.Version))
		confirm.SetConfirmImportance(widget.DangerImportance)
		confirm.Show()
	})
	rollbackRow := switchFieldAction(rollbackHint, rollback)
	resetHint := toolText("")
	reset := widget.NewButton("Reset required version…", func() {
		title, session, shownRevision := selected, t.session, revision
		current, ok := title.InstalledVersion()
		if !ok || session == nil {
			return
		}
		name := title.Name
		if name == "" {
			name = title.ID
		}
		message := fmt.Sprintf("Match the required game version for %s to the installed version (v%d)?\n\nThis leaves game files, saves and system firmware unchanged. The game may still need a system update.", name, current.Version)
		confirm := dialog.NewConfirm("Reset required version?", message, func(ok bool) {
			if !ok || session != t.session {
				return
			}
			if err := session.ResetRequiredVersion(shownRevision, title.ID, current); err != nil {
				showError(err)
				return
			}
			t.update()
		}, mainWindow)
		confirm.SetDismissText("Cancel")
		confirm.SetConfirmText(fmt.Sprintf("Reset to v%d", current.Version))
		confirm.Show()
	})
	resetRow := switchFieldAction(resetHint, reset)
	selection := container.NewVBox(switchFieldAction(detailsHeading, remove), updateHint, details, rollbackRow, resetRow)
	selection.Hide()
	refreshSelection := func(s switchlink.Snapshot) {
		visible := selected.ID != "" && s.Connected
		changed := selection.Visible() != visible
		setToolVisible(selection, visible)
		plan, canRollback := selected.RollbackPlan()
		setToolVisible(rollbackRow, canRollback)
		setToolVisible(rollback, canRollback && s.Device.Rollback)
		ready := visible && !s.CatalogPending && s.CatalogWarning == "" && !s.Job.Active()
		setToolEnabled(rollback, ready && canRollback && s.Device.Rollback)
		current, canReset := selected.InstalledVersion()
		setToolVisible(resetRow, canReset && s.Device.LaunchReset)
		setToolVisible(reset, canReset && s.Device.LaunchReset)
		setToolEnabled(reset, ready && canReset && s.Device.LaunchReset)
		if canReset && s.Device.LaunchReset {
			setLabel(resetHint, fmt.Sprintf("Still asked for a game update? Match the required version to v%d.", current.Version))
		}
		if canRollback {
			hint := rollbackDestination(plan)
			if !s.Device.Rollback {
				hint = "Update NXKit Companion to 1.22 or later to remove only the update."
			} else if s.CatalogWarning != "" {
				hint = "Refresh the complete title list before removing an update."
			} else if !s.Device.LaunchReset {
				hint += " Update Companion to 1.23 for launch warnings and version reset."
			}
			setLabel(rollbackHint, hint)
		}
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
	feedback := t.addJobFeedback(pane, func(action string) bool {
		return action == "delete" || action == "rollback" || action == "reset-version"
	},
		switchControlPanel(deletionProgress), func(s switchlink.Snapshot) {
			if s.Job.ID == 0 {
				setDeletionProgress("", false)
				return
			}
			_, _, deletionStatus.Importance = switchJobState(s.Job, s.Connected)
			message := "Deleting " + s.Job.Name + "…"
			switch {
			case !s.Connected:
				message = "Waiting for the Switch to confirm the result…"
			case s.Job.LaunchWarning != "":
				message = "Waiting for your choice…"
			case s.Job.Phase == "launch-warning":
				message = "Waiting for the Switch to confirm your choice…"
			case s.Job.Action == "reset-version":
				message = "Resetting required version for " + s.Job.Name + "…"
			case s.Job.Action == "rollback":
				message = "Removing update for " + s.Job.Name + "…"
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
	firmwareLabel := toolText("")
	firmwareHint, setFirmwareHint := newActivityStatus(firmwareLabel)
	var checked firmwareCheck
	var checking, incompatible bool
	var checkedKeys *keys.Keys
	var cancel context.CancelFunc
	check := func(input string) {
		if cancel != nil {
			cancel()
		}
		ctx, stop := context.WithCancel(context.Background())
		cancel = stop
		checking = true
		keyset := packageKeys()
		checkedKeys = keyset
		go func() {
			result := checkPackageFirmware(ctx, input, keyset)
			deps.updateUI(func() {
				if ctx.Err() == nil && path == input {
					checked, checking = result, false
					t.update()
				}
			})
		}()
	}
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
		check(path)
		selected.SetText(input)
		setFeedback("")
		t.update()
	}
	choose := widget.NewButtonWithIcon("Choose package…", theme.FileIcon(), func() {
		extensions := append(slices.Clone(switchlink.Extensions), ".00")
		deps.chooseFile("Choose a Switch package", []nativeFileFilter{extensionFilter("Switch packages", extensions...)}, pick)
	})
	run := widget.NewButton("Install", func() {
		if t.session == nil || path == "" || checking {
			return
		}
		session, input, destination, checkResult := t.session, path, target, checked
		install := func(confirmed string) {
			if t.session != session || path != input || target != destination || checking || checked != checkResult {
				return
			}
			if err := session.InstallWithFirmwareConfirmation(input, destination, confirmed); err != nil {
				setFeedback(err.Error())
				return
			}
			setFeedback("")
			t.update()
		}
		if incompatible {
			required := checked.required.String()
			confirmFirmware(filepath.Base(input), required, t.snapshot.Device.Firmware, func(ok bool) {
				if ok {
					install(required)
				}
			})
			return
		}
		install("")
	})
	run.Importance = widget.HighImportance
	progress := t.jobFeedback(pane, false)
	packageForm := switchControlPanel(
		connectionHint,
		switchPickerRow(choose, selected), firmwareHint,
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
		if path != "" && checkedKeys != packageKeys() {
			check(path)
		}
		firmwareMessage := ""
		incompatible = false
		if path != "" {
			if checking {
				firmwareMessage = "Checking firmware requirements…"
			} else {
				firmwareMessage, incompatible = checked.status(s.Device.Firmware)
			}
		}
		importance := widget.MediumImportance
		if incompatible || (!checking && checked.incomplete) {
			importance = widget.WarningImportance
		}
		if firmwareLabel.Importance != importance {
			firmwareLabel.Importance = importance
			firmwareLabel.Refresh()
		}
		if setFirmwareHint(firmwareMessage, checking && path != "") && pane.onLayout != nil {
			pane.onLayout()
		}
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
		setToolEnabled(run, ready && path != "" && !checking && !inspection.Pending && estimatedSpaceShortfall(selectedSpace, selectedEstimate) == 0)
	})
	return pane
}
