package gui

import (
	"errors"
	"fmt"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"
	"github.com/acheronfail/nxkit/lib/switchlink"
)

func estimatedSpaceShortfall(space switchlink.Space, estimate switchlink.SpaceEstimate) uint64 {
	if space.Capacity > 0 && estimate.Known && estimate.Maximum > space.Free {
		return estimate.Maximum - space.Free
	}
	return 0
}

func installSpaceText(space switchlink.Space, estimate switchlink.SpaceEstimate, multiple bool) string {
	if short := estimatedSpaceShortfall(space, estimate); short > 0 {
		return fmt.Sprintf("Need up to %s more. Change storage or free up space.", progressBytes(short))
	}
	free := "Free space unavailable"
	if space.Capacity > 0 {
		free = progressBytes(space.Free) + " free"
	}
	if !estimate.Known {
		return free
	}
	if estimate.Maximum == 0 {
		return free + "  ·  No new content to write"
	}
	if multiple {
		return free + "  ·  First file needs up to " + progressBytes(estimate.Maximum)
	}
	return free + "  ·  Up to " + progressBytes(estimate.Maximum) + " needed"
}

func enterSDFolder(initial string, choose func(string)) {
	entry := widget.NewEntry()
	entry.SetText("/" + initial)
	relativePath := func(value string) string {
		return strings.Trim(strings.TrimPrefix(strings.TrimSpace(value), "sdmc:"), "/")
	}
	entry.Validator = func(value string) error {
		if !switchlink.ValidSDFolder(relativePath(value)) {
			return errors.New("enter a valid path on the SD card")
		}
		return nil
	}
	dialog.ShowForm("Enter an SD folder", "Use folder", "Cancel",
		[]*widget.FormItem{widget.NewFormItem("SD path", entry)}, func(ok bool) {
			if ok {
				choose(relativePath(entry.Text))
			}
		}, mainWindow)
}

func (t *switchTools) chooseSDFolder(initial string, choose func(string)) {
	session := t.session
	if session == nil || !t.snapshot.Connected {
		return
	}
	manual := func() {
		enterSDFolder(initial, func(path string) {
			if t.session == session && t.snapshot.Connected {
				choose(path)
			}
		})
	}
	if !t.snapshot.Device.Storage {
		manual()
		return
	}

	directory := initial

	feedback, setFeedback := newActivityStatus(toolText(""))
	var body *fyne.Container

	var revision uint64
	var opened *dialog.CustomDialog
	var files *fileBrowser
	load := func(folder string) {
		if t.session != session {
			return
		}
		if err := session.BrowseFolders(folder); err != nil {
			if setFeedback(err.Error(), false) {
				body.Refresh()
			}
			return
		}
		directory = folder
		t.update()
	}
	files = newFileBrowser(4, func(dir string) { load(strings.TrimPrefix(dir, "/")) })
	files.sortBy.SetOptions([]string{"Name ↑", "Name ↓"})
	use := widget.NewButton("Use folder", func() {
		opened.Hide()
		choose(directory)
	})
	use.Importance = widget.HighImportance
	cancel := widget.NewButton("Cancel", func() { opened.Hide() })
	body = container.NewBorder(nil, switchFooter(use, cancel), nil, nil, container.NewVScroll(container.NewVBox(files.content, feedback)))
	opened = dialog.NewCustomWithoutButtons("Choose an SD folder", body, mainWindow)
	opened.Resize(fyne.NewSize(min(520, mainWindow.Canvas().Size().Width-12), min(460, mainWindow.Canvas().Size().Height-20)))
	opened.SetOnClosed(func() {
		t.folderBrowser = nil
		setFeedback("", false)
	})
	t.folderBrowser = func(s switchlink.Snapshot) {
		connected := t.session == session && s.Connected
		files.setBusy(!connected || s.Folders.Pending)
		setToolEnabled(use, connected && s.Folders.Path == directory && !s.Folders.Pending && s.Folders.Error == "" && s.Folders.Revision != 0)
		message := s.Folders.Error
		switch {
		case !connected:
			message = "Waiting for the Switch to reconnect."
		case s.Folders.Pending:
			message = "Reading SD folders…"

		}
		if setFeedback(message, t.session == session && (!connected || s.Folders.Pending)) {
			body.Refresh()
		}
		if connected && !s.Folders.Pending && revision != s.Folders.Revision {
			revision = s.Folders.Revision
			var rows []browserEntry
			for _, name := range s.Folders.Names {
				rows = append(rows, browserEntry{name: name, dir: true})
			}
			files.show("/"+directory, rows)
		}
	}
	opened.Show()
	load(initial)
}
