package gui

import (
	"cmp"
	"image/color"
	"path"
	"slices"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"
)

type browserColumn string

const (
	byName     browserColumn = "Name"
	byType     browserColumn = "Type"
	bySize     browserColumn = "Size"
	byModified browserColumn = "Modified"
)

func (e browserEntry) kind() string {
	if e.dir {
		return "Folder"
	}
	ext := strings.TrimPrefix(path.Ext(e.name), ".")
	if ext == "" || len(ext)+1 == len(e.name) {
		return "File"
	}
	return strings.ToUpper(ext)
}

// Use the same widths for headers and recycled list cells.
func browserCell(column browserColumn, content fyne.CanvasObject) *fyne.Container {
	var width float32
	switch column {
	case bySize:
		width = 100
	case byType:
		width = 74
	case byModified:
		width = 114
	}
	spacer := canvas.NewRectangle(color.Transparent)
	spacer.SetMinSize(fyne.NewSize(width, 0))
	return container.NewStack(spacer, content)
}

func (b *fileBrowser) setColumns(cols ...browserColumn) {
	if slices.Equal(b.columns, cols) {
		return
	}
	b.columns = cols
	if !slices.Contains(cols, b.order) {
		b.order = byName
		b.desc = false
	}
	b.headings = make(map[browserColumn]*widget.Button)
	trailing := container.NewHBox()
	for _, col := range cols {
		button := widget.NewButton(string(col), func() { b.sortColumn(col) })
		button.Importance = widget.LowImportance
		button.Alignment = widget.ButtonAlignLeading
		b.headings[col] = button
		if col != byName {
			if col == bySize {
				button.Alignment = widget.ButtonAlignTrailing
			}
			trailing.Add(browserCell(col, button))
		}
	}
	// Folder actions occupy the final column even when a device lacks sizes.
	if !slices.Contains(cols, bySize) {
		trailing.Add(browserCell(bySize, canvas.NewRectangle(color.Transparent)))
	}
	b.header.RemoveAll()
	b.header.Add(container.New(layout.NewCustomPaddedLayout(0, 0, 10, 10), container.NewBorder(nil, nil, nil, trailing, b.headings[byName])))
	b.updateHeadings()
	b.list.Refresh()
}

func (b *fileBrowser) updateHeadings() {
	for col, button := range b.headings {
		text := string(col)
		if col == b.order {
			if b.desc {
				text += " ↓"
			} else {
				text += " ↑"
			}
		}
		if button.Text != text {
			button.SetText(text)
		}
		setToolEnabled(button, !b.busy)
	}
}

func (b *fileBrowser) sortColumn(col browserColumn) {
	if b.busy {
		return
	}
	if b.order == col {
		b.desc = !b.desc
	} else {
		b.desc = col == bySize || col == byModified
	}
	b.order = col
	b.updateHeadings()
	// Remap the selection by source index, even for duplicate filenames.
	selected := make(map[int]bool)
	active, anchor := -1, -1
	for i := range b.chosen {
		selected[b.visible[i].index] = true
	}
	if b.selected >= 0 {
		active = b.visible[b.selected].index
	}
	if b.anchor >= 0 {
		anchor = b.visible[b.anchor].index
	}
	b.sortEntries()
	clear(b.chosen)
	for i, e := range b.visible {
		if selected[e.index] {
			b.chosen[i] = true
		}
		if e.index == active {
			b.selected = i
		}
		if e.index == anchor {
			b.anchor = i
		}
	}
	b.lastTap = time.Time{}
	b.list.Refresh()
	if b.selected >= 0 {
		b.list.ScrollTo(b.selected)
	} else {
		b.list.ScrollToTop()
	}
}

func (b *fileBrowser) sortEntries() {
	names := collate.New(language.Und, collate.Numeric, collate.IgnoreCase)
	slices.SortStableFunc(b.visible, func(a, c browserEntry) int {
		if a.dir != c.dir {
			if a.dir {
				return -1
			}
			return 1
		}
		var d int
		switch b.order {
		case byType:
			d = names.CompareString(a.kind(), c.kind())
		case byModified:
			if (a.modified == 0) != (c.modified == 0) {
				if a.modified == 0 {
					return 1
				}
				return -1
			}
			d = cmp.Compare(a.modified, c.modified)
		case bySize:
			d = cmp.Compare(a.size, c.size)
		default:
			d = names.CompareString(a.name, c.name)
		}
		if d == 0 {
			return names.CompareString(a.name, c.name)
		}
		if b.desc {
			return -d
		}
		return d
	})
}

func newBrowserCopyButton(copySelection func()) *widget.Button {
	button := widget.NewButtonWithIcon("Copy to computer…", theme.DownloadIcon(), copySelection)
	button.Importance = widget.HighImportance
	return button
}
