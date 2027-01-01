package gui

import (
	"errors"
	"runtime"

	"github.com/google/gousb"
)

const rcmUSBSetupScript = `set -eC
PATH=/usr/sbin:/usr/bin:/sbin:/bin
file=/etc/udev/rules.d/70-nxkit-rcm.rules
rule='SUBSYSTEM=="usb", ENV{DEVTYPE}=="usb_device", ATTR{idVendor}=="0955", ATTR{idProduct}=="7321", TAG+="uaccess"'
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
udevadm trigger --action=change --subsystem-match=usb --attr-match=idVendor=0955 --attr-match=idProduct=7321 || true`

const rcmUSBAccessCommands = "sudo /bin/sh <<'EOF'\n" + rcmUSBSetupScript + "\nEOF"

func isRCMUSBAccessError(err error) bool {
	return runtime.GOOS == "linux" && errors.Is(err, gousb.ErrorAccess)
}

func showRCMUSBAccessHelp() {
	showUSBRuleHelp("RCM USB permissions", "Set up USB access for the Switch in RCM (0955:7321). This grants the active desktop user access. Your desktop may ask for an administrator password.",
		rcmUSBAccessCommands, func() error { return setupUSBRule(rcmUSBSetupScript) },
		"USB rule installed. Reconnect the Switch in RCM, then select Inject again.")
}
