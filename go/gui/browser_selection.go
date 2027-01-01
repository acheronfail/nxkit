package gui

import (
	"fmt"
	"path"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/widget"
)

func (b *fileBrowser) selection() []browserEntry {
	selected := make([]browserEntry, 0, len(b.chosen))
	for i, e := range b.visible {
		if b.chosen[i] {
			selected = append(selected, e)
		}
	}
	return selected
}
func (b *fileBrowser) selectIndex(i int) { b.choose(i, 0) }
func (b *fileBrowser) choose(i int, mod fyne.KeyModifier) {
	if b.busy || i >= len(b.visible) || i < -1 {
		return
	}
	if !b.multi {
		mod = 0
	}
	switch {
	case i >= 0 && mod&fyne.KeyModifierShift != 0 && b.anchor >= 0:
		clear(b.chosen)
		for j := min(i, b.anchor); j <= max(i, b.anchor); j++ {
			b.chosen[j] = true
		}
	case i >= 0 && mod&(fyne.KeyModifierControl|fyne.KeyModifierSuper) != 0:
		if b.chosen[i] {
			delete(b.chosen, i)
			i = -1
			for j := range b.chosen {
				i = max(i, j)
			}
		} else {
			b.chosen[i] = true
		}
		b.anchor = i
	default:
		clear(b.chosen)
		if i >= 0 {
			b.chosen[i] = true
		}
		b.anchor = i
	}
	b.selected = i
	e := browserEntry{index: -1}
	if i >= 0 {
		e = b.visible[i]
		b.list.ScrollTo(i)
	}
	b.list.Refresh()
	text := b.summary
	if len(b.chosen) == 1 {
		text = e.name
		if e.dir {
			text += "  ·  Folder"
		} else if e.detail != "" {
			text += "  ·  " + e.detail
		}
		if e.modified > 0 {
			text += "  ·  Modified " + time.Unix(e.modified, 0).Format("2 Jan 2006, 15:04")
		}
	}
	if len(b.chosen) > 1 {
		text = fmt.Sprintf("%d selected", len(b.chosen))
	}
	setLabel(b.status, text)
	if b.onSelect != nil {
		b.onSelect(e)
	}
}
func (b *fileBrowser) selectAll() {
	if !b.multi || len(b.visible) == 0 || b.busy {
		return
	}
	b.anchor = 0
	b.choose(len(b.visible)-1, fyne.KeyModifierShift)
}
func (b *fileBrowser) copyPaths() {
	var paths []string
	for _, e := range b.selection() {
		paths = append(paths, path.Join(b.dir, e.name))
	}
	if len(paths) > 0 {
		fyne.CurrentApp().Clipboard().SetContent(strings.Join(paths, "\n"))
	}
}
func (r *browserRow) MouseDown(e *desktop.MouseEvent) { r.mod = e.Modifier }
func (r *browserRow) MouseUp(*desktop.MouseEvent)     {}
func (r *browserRow) TappedSecondary(e *fyne.PointEvent) {
	b := r.browser
	if b.busy || r.index < 0 || r.index >= len(b.visible) {
		return
	}
	if !b.chosen[r.index] {
		b.selectIndex(r.index)
	}
	b.focus(b.list)
	i := r.index
	var items []*fyne.MenuItem
	if len(b.chosen) == 1 && b.visible[i].dir {
		items = append(items, fyne.NewMenuItem("Open", func() { b.open(i) }))
	}
	for _, button := range b.actions {
		if button != nil && !button.Disabled() && button.Visible() {
			items = append(items, fyne.NewMenuItem(button.Text, button.OnTapped))
		}
	}
	items = append(items, fyne.NewMenuItem("Copy path", b.copyPaths))
	if b.multi {
		items = append(items, fyne.NewMenuItem("Select all", b.selectAll))
	}
	if c := fyne.CurrentApp().Driver().CanvasForObject(b.list); c != nil {
		widget.ShowPopUpMenuAtPosition(fyne.NewMenu("", items...), c, e.AbsolutePosition)
	}
}
