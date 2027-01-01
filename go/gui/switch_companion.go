package gui

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/acheronfail/nxkit/lib/nacp"
	"github.com/acheronfail/nxkit/lib/switchlink"
)

// Read the NACP display version from the embedded NRO, so development and
// packaged builds always compare against the app they can actually send.
func companionDisplayVersion(nro []byte) string {
	assets, err := readNROAssets(bytes.NewReader(nro), int64(len(nro)))
	if err != nil || assets.nacp == nil {
		return ""
	}
	var raw [0x4000]byte
	if _, err := io.ReadFull(assets.nacp, raw[:]); err != nil {
		return ""
	}
	return nacp.NewNacp(raw[:]).GetVersion()
}

func newerCompanion(candidate, current string) bool {
	parse := func(version string) (uint64, bool) {
		major, minor, ok := strings.Cut(version, ".")
		a, e1 := strconv.ParseUint(major, 10, 32)
		b, e2 := strconv.ParseUint(minor, 10, 32)
		return a<<32 | b, ok && e1 == nil && e2 == nil
	}
	a, ok := parse(candidate)
	b, valid := parse(current)
	return ok && valid && a > b
}

func companionInfo(device switchlink.Device, bundled string) string {
	var parts []string
	if device.Firmware != "" {
		parts = append(parts, "System "+device.Firmware)
	}
	if device.Mode != "" {
		parts = append(parts, device.Mode+" mode")
	}
	if bundled != "" {
		label := "Included Companion " + bundled
		if device.Version == bundled {
			label = "Companion is up to date"
		}
		if newerCompanion(device.Version, bundled) {
			label = "Your Switch has a newer Companion"
		}
		parts = append(parts, label)
	}
	return strings.Join(parts, "  ·  ")
}

func (t *switchTools) connection(deps toolsTabDependencies, onLayout func()) fyne.CanvasObject {
	return t.connectionControls(deps, onLayout, switchlink.LANAddresses)
}

func (t *switchTools) connectionControls(deps toolsTabDependencies, onLayout func(), listAddresses func() ([]string, error)) fyne.CanvasObject {
	address := widget.NewSelect(nil, nil)
	address.PlaceHolder = "IPv4 address"
	single := newPathLabel("")
	network := container.NewBorder(nil, nil, widget.NewLabel("Local IP"), nil, container.NewStack(address, single))
	refreshAddresses := func() {
		addresses, _ := listAddresses()
		if !slices.Contains(addresses, t.pairAddress) {
			t.pairAddress = ""
			if len(addresses) > 0 {
				t.pairAddress = addresses[0]
			}
		}
		address.SetOptions(addresses)
		setToolVisible(network, len(addresses) > 0)
		setToolVisible(single, len(addresses) == 1)
		setToolVisible(address, len(addresses) > 1)
		setLabel(single, t.pairAddress)
	}
	refreshAddresses()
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
		startConnection(func() (*switchlink.Session, error) { return switchlink.Start(t.pairAddress) },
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
			if selected == "Wi-Fi" {
				refreshAddresses()
			}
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
	save := saveCompanionButton(deps)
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
	refresh := widget.NewButtonWithIcon("Refresh", theme.ViewRefreshIcon(), func() {
		refreshAddresses()
		t.connectionErr = ""
		t.update()
	})
	refresh.Importance = widget.LowImportance
	wifiControls := container.NewVBox(network, container.NewHBox(wifi, refresh))
	usbControls := container.NewHBox(usb)
	connectionOptions := container.New(layout.NewCustomPaddedVBoxLayout(switchControlRowGap),
		mode, instructions, container.NewStack(usbControls, wifiControls))
	pairingHelp := toolText("")
	setup := container.NewVBox(subtleRule(), toolText("First time? Save NXKit Companion to the switch folder on your SD card."), container.NewHBox(save))
	bundled := companionDisplayVersion(companionNRO)
	update := widget.NewButton("Update companion", func() {
		session := t.session
		if session == nil {
			return
		}
		version := bundled
		if version == "" {
			version = "the version included with NXKit"
		}
		confirm := dialog.NewConfirm("Update NXKit Companion?", "Replace the Switch app with "+version+"? After the transfer, close Companion and reopen it from the Homebrew Menu.", func(ok bool) {
			if !ok || session != t.session {
				return
			}
			if err := session.UpdateCompanionData(companionNRO); err != nil {
				showError(err)
				return
			}
			t.update()
		}, mainWindow)
		confirm.SetDismissText("Cancel")
		confirm.SetConfirmText("Update companion")
		confirm.Show()
	})
	extra := toolText("")
	expanded := false
	var render func(switchlink.Snapshot)
	details := widget.NewButton("Details", func() { expanded = !expanded; render(t.snapshot) })
	details.Importance = widget.LowImportance

	connected := container.NewBorder(nil, nil, nil, details, status)
	actions := container.New(layout.NewRowWrapLayout(), update, usbHelp, stop, copyDiagnostics)
	copyDiagnostics.Importance = widget.LowImportance
	panel := container.New(layout.NewCustomPaddedVBoxLayout(switchControlRowGap), connected, connectionOptions, pairingHelp, thisCode, thisAddress, extra, actions, setup)
	var lastState string

	render = func(s switchlink.Snapshot) {
		active := s.Transport != ""
		usingWiFi := t.connectMode == "Wi-Fi"
		layoutChanged := connectionOptions.Visible() == active || wifiControls.Visible() != usingWiFi
		setToolVisible(connectionOptions, !active)
		mode.SetSelected(t.connectMode)
		if t.pairAddress != "" && address.Selected != t.pairAddress {
			address.SetSelected(t.pairAddress)
		}
		setToolVisible(usbControls, !usingWiFi)
		setToolVisible(wifiControls, usingWiFi)
		setToolEnabled(wifi, t.pairAddress != "")
		setToolVisible(thisAddress, s.Address != "" && !s.Paired)
		setToolVisible(thisCode, s.Transport == "Wi-Fi" && !s.Paired && s.PairCode != "")
		if !s.Connected {
			expanded = false
		}
		detailText := "Details"
		if expanded {
			detailText = "Less"
		}
		if details.Text != detailText {
			details.SetText(detailText)
		}

		setToolVisible(details, s.Connected)
		setToolVisible(stop, active)
		stopText := "Disconnect"
		if !s.Connected {
			stopText = "Cancel connection"
		}
		if stop.Text != stopText {
			stop.SetText(stopText)
		}
		busy := s.Connected && (s.Job.Active() || t.installs.running)
		setToolEnabled(stop, !busy)
		setToolVisible(usbHelp, runtime.GOOS == "linux" && s.USBAccessDenied)
		showTools := !s.Connected || expanded
		setToolVisible(copyDiagnostics, showTools && s.Diagnostics != "")
		setToolVisible(setup, !active && len(companionNRO) > 0)

		canUpdate := len(companionNRO) > 0 && s.Device.FileCopy
		newer := newerCompanion(bundled, s.Device.Version)
		updated := s.Job.Action == "update" && s.Job.State == "complete"
		offered := canUpdate && !updated && !newerCompanion(s.Device.Version, bundled)
		setToolVisible(update, s.Connected && offered && (newer || expanded || s.Device.Version == ""))
		setToolEnabled(update, s.Connected && offered && !busy)
		setToolVisible(actions, stop.Visible() || update.Visible() || usbHelp.Visible() || copyDiagnostics.Visible())
		info := companionInfo(s.Device, bundled)
		setLabel(extra, info)
		setToolVisible(extra, expanded && info != "")
		setLabel(pairing, s.Address)
		setLabel(code, s.PairCode)
		message := ""
		importance := widget.MediumImportance
		switch {
		case s.Connected:
			message = "Connected via " + s.Transport
			if s.Device.Version != "" {
				message += "  ·  Companion " + s.Device.Version
			}
			importance = widget.SuccessImportance
			if newer && canUpdate {
				message = s.Transport + "  ·  Companion " + s.Device.Version + "  ·  " + bundled + " available"
				importance = widget.MediumImportance
			}
			if s.Job.Action == "update" {
				switch s.Job.State {
				case "queued", "running":
					message, importance = "Updating Companion…", widget.MediumImportance
					if s.Job.Total > 0 {
						message = fmt.Sprintf("Updating Companion… %.0f%%", 100*float64(s.Job.Written)/float64(s.Job.Total))
					}
				case "complete":
					message = "Companion updated. Close and reopen it on your Switch."
				default:
					message, importance = "Companion update stopped. "+s.Job.Message, widget.DangerImportance
				}
			}
			if busy {
				setLabel(pairingHelp, "Wait for the current task to finish before disconnecting.")
			} else {
				setLabel(pairingHelp, "")
			}
		case s.Transport == "USB":
			message = s.USBIssue
			if message == "" {
				message = "Waiting for NXKit Companion over USB"
			} else {
				importance = widget.WarningImportance
			}
			if runtime.GOOS == "linux" && s.USBAccessDenied {
				setLabel(pairingHelp, "Check Linux USB permissions. NXKit will keep trying to connect.")
			} else {
				setLabel(pairingHelp, "Connect a USB data cable and press Y in NXKit Companion.")
			}
		case s.Paired:
			message = "Waiting for the Switch to respond"
			importance = widget.WarningImportance
			setLabel(pairingHelp, "Keep NXKit Companion open. Start a new session to pair again.")
		case active && s.DiscoveryName != "":
			message = "Discoverable as " + s.DiscoveryName
			setLabel(pairingHelp, "Press A in NXKit Companion. Enter the four-digit code on your first connection.")
		case active:
			message = "Waiting for the Switch to pair"
			setLabel(pairingHelp, "Press X in NXKit Companion and enter the manual address. The four-digit code is needed once.")
		default:
			if usingWiFi && t.pairAddress == "" {
				message = "Connect to a local network, then select Refresh."
				importance = widget.WarningImportance
				setLabel(instructions, "")
			} else if usingWiFi {
				setLabel(instructions, "Use the same network as your Switch.")
			} else {
				setLabel(instructions, "Open NXKit Companion and connect a USB data cable.")
			}
			setLabel(pairingHelp, "")
		}
		if !active && t.connectionErr != "" {
			message, importance = t.connectionErr, widget.DangerImportance
		}
		if statusLabel.Importance != importance {
			statusLabel.Importance = importance
			statusLabel.Refresh()
		}
		statusChanged := setStatus(message, active && !s.Connected && s.USBIssue == "")
		setToolVisible(connected, message != "" || details.Visible())
		setToolVisible(pairingHelp, pairingHelp.Text != "")
		setToolVisible(instructions, instructions.Text != "")
		layoutState := fmt.Sprint(t.pairAddress, len(address.Options), active, s.Connected, expanded, update.Visible(), copyDiagnostics.Visible(), thisCode.Visible(), thisAddress.Visible(), usbHelp.Visible(), pairingHelp.Text, extra.Text)
		if layoutState != lastState {
			lastState = layoutState
			layoutChanged = true
			panel.Refresh()
		}

		if (layoutChanged || statusChanged) && onLayout != nil {
			onLayout()
		}
	}
	t.render = append(t.render, render)
	render(t.snapshot)
	return panel
}

func saveCompanionButton(deps toolsTabDependencies) *widget.Button {
	return widget.NewButton("Save Companion…", func() {
		deps.saveFile("Save the NXKit Switch app", switchlink.CompanionFilename,
			[]nativeFileFilter{extensionFilter("Homebrew apps", ".nro")}, func(path string) {
				if err := os.WriteFile(path, companionNRO, 0644); err != nil {
					showError(err)
				}
			})
	})
}
