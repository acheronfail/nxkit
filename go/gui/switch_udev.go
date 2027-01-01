package gui

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

// Only pass fixed, application-owned commands to the privileged shell.
const usbSetupScript = `set -eC
PATH=/usr/sbin:/usr/bin:/sbin:/bin
file=/etc/udev/rules.d/70-nxkit-companion.rules
rule='SUBSYSTEM=="usb", ENV{DEVTYPE}=="usb_device", ATTR{idVendor}=="057e", ATTR{idProduct}=="3000", TAG+="uaccess"'
if [ -L "$file" ] || [ -e "$file" ]; then
    if [ -L "$file" ] || [ ! -f "$file" ] || [ "$(cat "$file")" != "$rule" ]; then
        echo "Review the existing $file before continuing." >&2
        exit 1
    fi
else
    umask 022
    printf '%s\n' "$rule" > "$file"
fi
udevadm control --reload-rules
udevadm trigger --action=change --subsystem-match=usb --attr-match=idVendor=057e --attr-match=idProduct=3000 || true`

const usbAccessCommands = "sudo /bin/sh <<'EOF'\n" + usbSetupScript + "\nEOF"

func setupCompanionUSB() error {
	return setupUSBRule(usbSetupScript)
}

func setupUSBRule(script string) error {
	output, err := exec.Command("pkexec", "--disable-internal-agent", "/bin/sh", "-c", script).CombinedOutput()
	if err == nil {
		return nil
	}
	if errors.Is(err, exec.ErrNotFound) {
		return errors.New("pkexec is unavailable. Copy the commands below and run them in a terminal.")
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		switch exit.ExitCode() {
		case 126:
			return errors.New("Setup cancelled.")
		case 127:
			return errors.New("Could not get administrator approval. Try the terminal commands below.")
		}
	}
	return fmt.Errorf("Could not set up udev (%v). %s", err, strings.TrimSpace(string(output)))
}

func showUSBAccessHelp() {
	showUSBRuleHelp("USB permission denied", "Linux denied USB access to the Switch (057e:3000). Set up a udev rule to grant the active desktop user access. Your desktop may ask for an administrator password.", usbAccessCommands, setupCompanionUSB,
		"USB rule installed. NXKit retries automatically. If the Switch doesn’t connect, unplug it and reconnect it with USB mode active in NXKit Companion.")
}

func showUSBRuleHelp(title, message, commands string, setupRule func() error, success string) {
	status := toolText(message)
	setup := widget.NewButton("Set up udev", nil)
	setup.Importance = widget.HighImportance
	setup.OnTapped = func() {
		setup.Disable()
		status.SetText("Waiting for administrator approval and udev setup…")
		runTask(func() {
			err := setupRule()
			fyne.Do(func() {
				if err != nil {
					status.SetText(err.Error())
					setup.Enable()
					return
				}
				status.SetText(success)
				setup.SetText("Setup complete")
			})
		})
	}
	commandLabel := widget.NewLabel(commands)
	commandLabel.TextStyle.Monospace = true
	commandLabel.Wrapping = fyne.TextWrapBreak
	copyCommands := widget.NewButtonWithIcon("Copy commands", theme.ContentCopyIcon(), func() {
		fyne.CurrentApp().Clipboard().SetContent(commands)
	})
	body := container.NewVBox(status, setup, widget.NewSeparator(),
		toolText("For manual setup, run these commands in a terminal, then reconnect the Switch."), copyCommands,
		widget.NewAccordion(widget.NewAccordionItem("View commands", commandLabel)))
	help := dialog.NewCustom(title, "Close", container.NewVScroll(body), mainWindow)
	size := mainWindow.Canvas().Size()
	help.Resize(fyne.NewSize(min(600, size.Width-12), min(440, size.Height-12)))
	help.Show()
}
