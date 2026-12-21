package gui

import (
	"context"
	"fmt"

	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"
	"github.com/acheronfail/nxkit/lib/cnmt"
	"github.com/acheronfail/nxkit/lib/keys"
	"github.com/acheronfail/nxkit/lib/packagefile"
)

type firmwareCheck struct {
	required   cnmt.SystemVersion
	incomplete bool
}

func checkPackageFirmware(ctx context.Context, path string, keyset *keys.Keys) firmwareCheck {
	image, err := packagefile.Open(path)
	if err != nil {
		return firmwareCheck{incomplete: true}
	}
	defer image.Close()
	metadata, err := image.ReadMetadata(ctx, keyset)
	check := firmwareCheck{incomplete: err != nil || metadata.EncryptedSkipped != 0 || len(metadata.Warnings) > 0 || len(metadata.Titles) == 0}
	for _, title := range metadata.Titles {
		if title.Partition != "" && title.Partition != "secure" {
			continue
		}
		check.required = max(check.required, title.RequiredSystemVersion)
	}
	return check
}

func (c firmwareCheck) status(firmware string) (string, bool) {
	current, known := cnmt.ParseSystemVersion(firmware)
	if known && c.required > current {
		return firmwareWarning(c.required.String(), current.String()), true
	}
	if c.incomplete {
		return "Could not verify all firmware requirements. Check prod.keys in Settings or use Companion 1.22 or later to check during installation.", false
	}
	if c.required != 0 {
		return "Requires Horizon " + c.required.String() + " or later.", false
	}
	return "", false
}

func firmwareWarning(required, current string) string {
	return fmt.Sprintf("Requires Horizon %s or later. This Switch runs %s. You may need a system update to launch the game.", required, current)
}

func confirmFirmware(name, required, current string, answer func(bool)) *dialog.ConfirmDialog {
	confirm := dialog.NewConfirm("Install despite firmware warning?", name+"\n\n"+firmwareWarning(required, current), answer, mainWindow)
	confirm.SetDismissText("Cancel")
	confirm.SetConfirmText("Install anyway")
	confirm.SetConfirmImportance(widget.WarningImportance)
	confirm.Show()
	return confirm
}
