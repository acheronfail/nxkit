package gui

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"runtime"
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
	save := widget.NewButton("Save Companion…", func() {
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
	setup := newSectionHeading("Connect your Switch")
	connected := container.NewBorder(nil, nil, nil, container.NewHBox(update, details), status)
	tools := container.New(layout.NewRowWrapLayout(), save, copyDiagnostics, stop)
	panel := container.New(layout.NewCustomPaddedVBoxLayout(switchControlRowGap), connected, setup, instructions, usbHelp, connectionOptions, thisCode, thisAddress, extra, tools)
	var lastState string

	render = func(s switchlink.Snapshot) {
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
		setToolVisible(setup, !s.Connected)
		setToolVisible(details, s.Connected)
		setToolVisible(stop, active && (!s.Connected || expanded))
		setToolEnabled(stop, !s.Connected || !s.Job.Active())
		setToolVisible(usbHelp, runtime.GOOS == "linux" && s.USBAccessDenied)
		showTools := !s.Connected || expanded
		setToolVisible(copyDiagnostics, showTools && s.Diagnostics != "")
		setToolVisible(save, showTools && len(companionNRO) > 0)
		setToolVisible(tools, save.Visible() || copyDiagnostics.Visible() || stop.Visible())
		canUpdate := len(companionNRO) > 0 && s.Device.FileCopy
		newer := newerCompanion(bundled, s.Device.Version)
		updated := s.Job.Action == "update" && s.Job.State == "complete"
		offered := canUpdate && !updated && !newerCompanion(s.Device.Version, bundled)
		setToolVisible(update, s.Connected && offered && (newer || expanded || s.Device.Version == ""))
		setToolEnabled(update, s.Connected && offered && !s.Job.Active() && !t.installs.running)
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
				setLabel(instructions, "Open NXKit Companion on the Switch. First time? Save it to the switch folder on your SD card.")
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
		setToolVisible(connected, message != "" || details.Visible())
		layoutState := fmt.Sprint(active, s.Connected, expanded, update.Visible(), tools.Visible(), thisCode.Visible(), thisAddress.Visible())
		if layoutState != lastState {
			lastState = layoutState
			layoutChanged = true
			panel.Refresh()
		}
		setToolVisible(instructions, instructions.Text != "")
		if (layoutChanged || statusChanged) && pane.onLayout != nil {
			pane.onLayout()
		}
	}
	t.render = append(t.render, render)
	render(t.snapshot)
	return panel
}
