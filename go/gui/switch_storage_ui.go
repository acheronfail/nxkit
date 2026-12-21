package gui

import (
	"errors"
	"fmt"
	"image/color"
	"path"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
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
	location := newPathLabel("/" + directory)
	feedback, setFeedback := newActivityStatus(toolText(""))
	var body *fyne.Container
	var listing []string
	var revision uint64
	var opened *dialog.CustomDialog
	var list *widget.List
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
		listing = nil
		list.UnselectAll()
		list.Refresh()
		t.update()
	}
	list = widget.NewList(func() int { return len(listing) }, func() fyne.CanvasObject {
		return container.NewBorder(nil, nil, widget.NewIcon(theme.FolderIcon()), nil, newPathLabel(""))
	}, func(id widget.ListItemID, object fyne.CanvasObject) {
		setLabel(object.(*fyne.Container).Objects[0].(*widget.Label), listing[id])
	})
	list.OnSelected = func(id widget.ListItemID) {
		if id >= 0 && id < len(listing) {
			load(path.Join(directory, listing[id]))
		}
	}
	up := widget.NewButtonWithIcon("Up", theme.NavigateBackIcon(), func() {
		parent := path.Dir(directory)
		if parent == "." {
			parent = ""
		}
		load(parent)
	})
	use := widget.NewButton("Use folder", func() {
		opened.Hide()
		choose(directory)
	})
	use.Importance = widget.HighImportance
	enter := widget.NewButton("Enter path…", func() {
		opened.Hide()
		initial = directory
		manual()
	})
	cancel := widget.NewButton("Cancel", func() { opened.Hide() })
	space := canvas.NewRectangle(color.Transparent)
	space.SetMinSize(fyne.NewSize(1, 210))
	confirmation := container.New(layout.NewCustomPaddedHBoxLayout(controlGap), cancel, use)
	body = container.NewBorder(container.NewVBox(container.NewBorder(nil, nil, up, nil, location), feedback),
		switchFooter(confirmation, enter), nil, nil, container.NewStack(space, list))
	opened = dialog.NewCustomWithoutButtons("Choose an SD folder", body, mainWindow)
	opened.Resize(fyne.NewSize(min(520, mainWindow.Canvas().Size().Width-12), 350))
	opened.SetOnClosed(func() {
		t.folderBrowser = nil
		setFeedback("", false)
	})
	t.folderBrowser = func(s switchlink.Snapshot) {
		setLabel(location, "/"+directory)
		connected := t.session == session && s.Connected
		setToolEnabled(up, connected && directory != "" && !s.Folders.Pending)
		setToolEnabled(use, connected && !s.Folders.Pending && s.Folders.Error == "" && s.Folders.Revision != 0)
		setToolEnabled(enter, connected)
		setToolVisible(list, connected && !s.Folders.Pending)
		message := s.Folders.Error
		switch {
		case !connected:
			message = "Waiting for the Switch to reconnect."
		case s.Folders.Pending:
			message = "Reading SD folders…"
		case message == "" && len(s.Folders.Names) == 0:
			message = "No subfolders"
		}
		if setFeedback(message, t.session == session && (!connected || s.Folders.Pending)) {
			body.Refresh()
		}
		if connected && !s.Folders.Pending && revision != s.Folders.Revision {
			revision = s.Folders.Revision
			listing = s.Folders.Names
			list.Refresh()
			list.ScrollToTop()
		}
	}
	opened.Show()
	load(initial)
}
