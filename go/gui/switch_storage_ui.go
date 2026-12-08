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

type switchDestination struct {
	button *widget.Button
	space  *widget.Label
	status *widget.Label
}

func newSwitchDestination(name string, choose func()) switchDestination {
	button := widget.NewButton(name, choose)
	button.Alignment = widget.ButtonAlignLeading
	return switchDestination{button: button, space: toolText("Free space unavailable"), status: toolText("")}
}

func (d switchDestination) content() fyne.CanvasObject {
	return container.NewVBox(d.button, d.space, d.status)
}

func estimatedSpaceShortfall(space switchlink.Space, estimate switchlink.SpaceEstimate) uint64 {
	if space.Capacity > 0 && estimate.Known && estimate.Maximum > space.Free {
		return estimate.Maximum - space.Free
	}
	return 0
}

func (d switchDestination) render(space switchlink.Space, estimate switchlink.SpaceEstimate, selected, ready, connected bool) {
	name, status := "Free space unavailable", ""
	if !connected {
		name = "— free"
	} else if space.Capacity > 0 {
		name = progressBytes(space.Free) + " free"
	}
	shortfall := uint64(0)
	if connected {
		shortfall = estimatedSpaceShortfall(space, estimate)
	}
	importance := widget.MediumImportance
	if shortfall > 0 {
		importance = widget.DangerImportance
		if estimate.Minimum > space.Free {
			status = fmt.Sprintf("Not enough space · at least %s short", progressBytes(estimate.Minimum-space.Free))
		} else {
			status = "Estimated shortfall · " + progressBytes(shortfall)
		}
	} else if connected && estimate.Known {
		switch {
		case estimate.Maximum == 0:
			status = "No new content to write"
		default:
			status = "Up to " + progressBytes(estimate.Maximum) + " to install"
		}
	}
	if d.status.Importance != importance {
		d.status.Importance = importance
		d.status.Refresh()
	}
	setLabel(d.status, status)
	setToolVisible(d.status, status != "")
	setLabel(d.space, name)
	setSwitchLabelsEnabled(connected, d.space)
	buttonImportance := widget.MediumImportance
	if selected {
		buttonImportance = widget.HighImportance
	}
	if d.button.Importance != buttonImportance {
		d.button.Importance = buttonImportance
		d.button.Refresh()
	}
	setToolEnabled(d.button, ready && shortfall == 0)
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
