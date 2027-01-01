package gui

import (
	"errors"
	"path"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"
	"github.com/acheronfail/nxkit/lib/switchlink"
)

func (t *switchTools) sdEditControls(b *fileBrowser, create *widget.Button, revision *uint64, feedback func(string)) (*widget.Button, *widget.Button) {
	edit := func(action, destination string) {
		s, rev := t.session, *revision
		if s == nil || b.busy || !t.snapshot.Device.SDManage {
			return
		}
		var name string
		if action != "Create" {
			items := b.selection()
			if len(items) != 1 {
				return
			}
			name = items[0].name
		}
		run := func(value string) {
			if s != t.session {
				return
			}
			var err error
			switch action {
			case "Create":
				err = s.CreateSDFolder(rev, value)
			case "Rename":
				err = s.RenameSDEntry(rev, name, value)
			case "Move":
				err = s.MoveSDEntry(rev, name, strings.Trim(value, "/"))
			}
			if err != nil {
				feedback(err.Error())
				return
			}
			feedback("")
			t.update()
		}
		if destination != "" {
			dialog.ShowConfirm("Move item?", "Move "+name+" to "+destination+"?", func(ok bool) {
				if ok {
					run(destination)
				}
			}, mainWindow)
			return
		}
		input := widget.NewEntry()
		title, label := "New folder", "Folder name"
		if action == "Rename" {
			title, label = "Rename item", "New name"
			input.SetText(name)
		}
		if action == "Move" {
			title, label = "Move "+name, "Destination folder"
			input.SetText(b.dir)
		}
		input.Validator = func(v string) error {
			if action == "Move" {
				if v != "" && switchlink.ValidSDFolder(strings.Trim(v, "/")) {
					return nil
				}
				return errors.New("enter an existing SD folder path")
			}
			if v == "" || strings.Contains(v, "/") || !switchlink.ValidSDFolder(v) {
				return errors.New("enter a valid name")
			}
			return nil
		}
		form := dialog.NewForm(title, action, "Cancel", []*widget.FormItem{widget.NewFormItem(label, input)}, func(ok bool) {
			if ok {
				run(input.Text)
			}
		}, mainWindow)
		form.Resize(fyne.NewSize(440, 180))
		form.Show()
		mainWindow.Canvas().Focus(input)
	}
	create.OnTapped = func() { edit("Create", "") }
	b.onDrag = func(e browserEntry, pos fyne.Position, end bool) {
		target := ""
		if !b.busy && t.snapshot.Device.SDManage {
			if dest, ok := b.entryAt(pos); ok && dest.dir && dest.name != e.name {
				target = path.Join(b.dir, dest.name)
			} else if b.dir != "/" && positionInObject(pos, b.up) {
				target = path.Dir(b.dir)
			}
		}
		if end {
			b.highlight("")
			if target != "" {
				edit("Move", target)
			}
		} else {
			b.highlight(target)
		}
	}
	return widget.NewButton("Rename…", func() { edit("Rename", "") }), widget.NewButton("Move…", func() { edit("Move", "") })
}
