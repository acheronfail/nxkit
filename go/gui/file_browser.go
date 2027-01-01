package gui

import (
	"cmp"
	"fmt"
	"image/color"
	"path"
	"slices"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"
)

// Rows keep their original index even while sorted or filtered. File operations
// must resolve against the listing that supplied the row, never its position.
type browserEntry struct {
	name     string
	dir      bool
	size     int64
	modified int64
	detail   string
	index    int
}

type browserLocation struct {
	dir, query, selected string
	offset               float32
}

type fileBrowser struct {
	multi                            bool
	chosen                           map[int]bool
	anchor                           int
	actions                          []*widget.Button
	summary                          string
	content                          *fyne.Container
	list                             *browserList
	search                           *widget.Entry
	sortBy                           *widget.Select
	crumbs                           *fyne.Container
	back, forward, up, edit, refresh *widget.Button
	status                           *widget.Label
	frame                            *fyne.Container
	height                           *canvas.Rectangle
	rows                             int
	dir                              string
	rowHeight                        float32
	entries, visible                 []browserEntry
	selected                         int
	busy                             bool
	history                          []browserLocation
	cursor, pending                  int
	navigate                         func(string)
	reload                           func()
	onSelect                         func(browserEntry)
	onOpen                           func(browserEntry)
	onDrag                           func(browserEntry, fyne.Position, bool)
	dropTarget                       string
	lastTap                          time.Time
}

type browserList struct {
	widget.List
	browser *fileBrowser
}

func newFileBrowser(rows int, navigate func(string)) *fileBrowser {
	b := &fileBrowser{chosen: make(map[int]bool), anchor: -1, rows: rows, dir: "/", selected: -1, cursor: -1, pending: -1, navigate: navigate}
	b.search = widget.NewEntry()
	b.search.SetPlaceHolder("Search entries")
	b.search.OnChanged = func(string) { b.filter() }
	b.search.OnSubmitted = func(string) {
		if len(b.visible) > 0 {
			b.selectIndex(0)
			b.focus(b.list)
		}
	}
	clearSearch := widget.NewButtonWithIcon("", theme.ContentClearIcon(), func() { b.search.SetText("") })
	clearSearch.Importance = widget.LowImportance
	b.search.ActionItem = clearSearch
	b.sortBy = widget.NewSelect([]string{"Name ↑", "Name ↓", "Type", "Size ↓", "Size ↑"}, nil)
	b.sortBy.SetSelectedIndex(0)
	b.sortBy.OnChanged = func(string) { b.filter() }
	b.status = toolText("")
	b.status.Importance = widget.LowImportance
	b.list = &browserList{browser: b}
	b.list.ExtendBaseWidget(b.list)
	b.list.Length = func() int { return len(b.visible) }
	b.list.CreateItem = func() fyne.CanvasObject { return newBrowserRow(b) }
	b.list.UpdateItem = func(i int, o fyne.CanvasObject) { o.(*browserRow).bind(i) }
	b.list.HideSeparators = true
	b.rowHeight = b.list.CreateItem().MinSize().Height + theme.Padding()
	b.list.OnSelected = func(i int) { b.list.UnselectAll(); b.selectIndex(i) }
	b.height = canvas.NewRectangle(color.Transparent)
	b.frame = newFileListFrame(container.NewStack(b.height, container.NewThemeOverride(b.list, browserTheme{theme.Current()})))
	b.content = container.New(layout.NewCustomPaddedVBoxLayout(controlGap))
	if navigate != nil {
		b.back = widget.NewButton("Back", func() { b.travel(-1) })
		b.forward = widget.NewButton("Forward", func() { b.travel(1) })
		b.up = widget.NewButtonWithIcon("Up", theme.MoveUpIcon(), func() { b.goTo(path.Dir(b.dir)) })
		b.edit = widget.NewButton("Enter path…", b.enterPath)
		b.refresh = widget.NewButtonWithIcon("Refresh", theme.ViewRefreshIcon(), func() {
			if b.reload != nil {
				b.reload()
			}
		})
		b.refresh.Hide()
		b.crumbs = container.NewHBox()
		b.content.Add(container.NewBorder(nil, nil, container.NewHBox(b.back, b.forward, b.up), container.NewHBox(b.edit, b.refresh)))
		trail := container.NewHScroll(b.crumbs)
		trail.SetMinSize(fyne.NewSize(0, 34))
		b.content.Add(trail)
		b.updateNav()
	}
	b.content.Add(container.NewBorder(nil, nil, nil, b.sortBy, b.search))
	b.content.Add(b.frame)
	b.content.Add(b.status)
	return b
}

func (b *fileBrowser) focus(f fyne.Focusable) {
	if c := fyne.CurrentApp().Driver().CanvasForObject(b.list); c != nil {
		c.Focus(f)
	}
}

func (b *fileBrowser) enterPath() {
	if b.busy || b.navigate == nil || mainWindow == nil {
		return
	}
	field := widget.NewEntry()
	field.SetText(b.dir)
	dialog.ShowForm("Go to folder", "Open", "Cancel", []*widget.FormItem{widget.NewFormItem("Path", field)}, func(ok bool) {
		if ok {
			b.goTo(path.Clean("/" + strings.TrimPrefix(strings.TrimSpace(field.Text), "sdmc:")))
		}
	}, mainWindow)
}

func (b *fileBrowser) remember() {
	if b.cursor < 0 {
		return
	}
	loc := browserLocation{dir: b.dir, query: b.search.Text, offset: b.list.GetScrollOffset()}
	if b.selected >= 0 {
		loc.selected = b.visible[b.selected].name
	}
	b.history[b.cursor] = loc
}

func (b *fileBrowser) travel(delta int) {
	i := b.cursor + delta
	if b.busy || i < 0 || i >= len(b.history) {
		return
	}
	b.pending = i
	b.navigate(b.history[i].dir)
}

func (b *fileBrowser) goTo(dir string) {
	if b.busy || b.navigate == nil || dir == b.dir {
		return
	}
	b.pending = -1
	b.navigate(dir)
}

func (b *fileBrowser) updateNav() {
	if b.navigate == nil {
		return
	}
	setToolEnabled(b.back, !b.busy && b.cursor > 0)
	setToolEnabled(b.forward, !b.busy && b.cursor+1 < len(b.history))
	setToolEnabled(b.up, !b.busy && b.dir != "/")
	setToolEnabled(b.edit, !b.busy)
	setToolVisible(b.refresh, b.reload != nil)
	setToolEnabled(b.refresh, !b.busy)
}

func (b *fileBrowser) setBusy(busy bool) {
	if b.busy == busy {
		return
	}
	b.busy = busy
	setToolEnabled(b.search, !busy)
	setToolEnabled(b.sortBy, !busy)
	b.updateNav()
	b.list.Refresh()
}

func (b *fileBrowser) show(dir string, entries []browserEntry) {
	if b.navigate != nil {
		if b.entries != nil {
			b.remember()
		}
		if b.pending >= 0 && b.history[b.pending].dir == dir {
			b.cursor = b.pending
		} else if b.cursor < 0 || b.dir != dir {
			b.history = append(b.history[:b.cursor+1], browserLocation{dir: dir})
			b.cursor++
		}
		b.pending = -1
		b.dir = dir
		b.crumbs.RemoveAll()
		current := "/"
		for _, part := range strings.Split(dir, "/") {
			if part == "" && current == "/" && len(b.crumbs.Objects) > 0 {
				continue
			}
			current = path.Join(current, part)
			target := current
			if target == dir {
				b.crumbs.Add(widget.NewLabelWithStyle(cmp.Or(part, "/"), fyne.TextAlignLeading, fyne.TextStyle{Bold: true}))
			} else {
				link := widget.NewButton(cmp.Or(part, "/"), func() { b.goTo(target) })
				link.Importance = widget.LowImportance
				b.crumbs.Add(link)
				b.crumbs.Add(widget.NewIcon(theme.NavigateNextIcon()))
			}
		}
		b.updateNav()
	}
	b.entries = entries
	for i := range entries {
		entries[i].index = i
	}
	var loc browserLocation
	if b.cursor >= 0 {
		loc = b.history[b.cursor]
	}
	change := b.search.OnChanged
	b.search.OnChanged = nil
	b.search.SetText(loc.query)
	b.search.OnChanged = change
	b.filter()
	if loc.selected != "" {
		for i, e := range b.visible {
			if e.name == loc.selected {
				b.selectIndex(i)
				break
			}
		}
	}
	if loc.offset > 0 {
		b.list.ScrollToOffset(loc.offset)
	}
}

func (b *fileBrowser) filter() {
	b.selected, b.anchor = -1, -1
	clear(b.chosen)
	b.lastTap = time.Time{}
	query := strings.ToLower(strings.TrimSpace(b.search.Text))
	b.visible = b.visible[:0]
	for _, e := range b.entries {
		if strings.Contains(strings.ToLower(e.name), query) {
			b.visible = append(b.visible, e)
		}
	}
	names := collate.New(language.Und, collate.Numeric, collate.IgnoreCase)
	mode := b.sortBy.SelectedIndex()
	slices.SortStableFunc(b.visible, func(a, c browserEntry) int {
		if a.dir != c.dir {
			if a.dir {
				return -1
			}
			return 1
		}
		if mode == 5 || mode == 6 {
			if d := cmp.Compare(a.modified, c.modified); d != 0 {
				if mode == 5 {
					return -d
				}
				return d
			}
		}
		if !a.dir {
			switch mode {
			case 2:
				if d := names.CompareString(path.Ext(a.name), path.Ext(c.name)); d != 0 {
					return d
				}
			case 3, 4:
				if d := cmp.Compare(a.size, c.size); d != 0 {
					if mode == 3 {
						return -d
					}
					return d
				}
			}
		}
		d := names.CompareString(a.name, c.name)
		if mode == 1 {
			return -d
		}
		return d
	})
	n := len(b.visible)
	b.height.SetMinSize(fyne.NewSize(0, float32(min(b.rows, n))*b.rowHeight))
	setToolVisible(b.frame, n > 0)
	text := fmt.Sprintf("%d of %d entries", n, len(b.entries))
	if n == 0 {
		text = "This folder is empty."
		if query != "" {
			text = "No matches. Try another name or clear the search."
		}
	}
	b.summary = text
	setLabel(b.status, text)
	b.list.Refresh()
	b.list.ScrollToTop()
	if b.onSelect != nil {
		b.onSelect(browserEntry{index: -1})
	}
	b.content.Refresh()
}

func (b *fileBrowser) open(i int) {
	if b.busy || i < 0 || i >= len(b.visible) {
		return
	}
	e := b.visible[i]
	if e.dir {
		b.goTo(path.Join(b.dir, e.name))
	} else if b.onOpen != nil {
		b.selectIndex(i)
		b.onOpen(e)
	}
}

func (l *browserList) TypedKey(k *fyne.KeyEvent) {
	b := l.browser
	if b.busy {
		return
	}
	switch k.Name {
	case fyne.KeyDown:
		b.selectIndex(min(len(b.visible)-1, b.selected+1))
	case fyne.KeyUp:
		b.selectIndex(max(0, b.selected-1))
	case fyne.KeyHome:
		b.selectIndex(0)
	case fyne.KeyEnd:
		b.selectIndex(len(b.visible) - 1)
	case fyne.KeyReturn, fyne.KeyEnter, fyne.KeySpace:
		if len(b.chosen) > 1 {
			if len(b.actions) > 0 && !b.actions[0].Disabled() {
				b.actions[0].OnTapped()
			}
			return
		}
		b.open(b.selected)
	case fyne.KeyBackspace:
		b.goTo(path.Dir(b.dir))
	case fyne.KeyEscape:
		if b.selected >= 0 {
			b.selectIndex(-1)
		} else {
			b.search.SetText("")
		}
	case fyne.KeyF5:
		if b.reload != nil {
			b.reload()
		}
	}
}
func (l *browserList) TypedShortcut(s fyne.Shortcut) {
	b := l.browser
	if b.busy {
		return
	}
	if k, ok := s.(fyne.KeyboardShortcut); ok && k.Mod()&(fyne.KeyModifierControl|fyne.KeyModifierSuper) != 0 {
		switch k.Key() {
		case fyne.KeyA:
			b.selectAll()
		case fyne.KeyC:
			b.copyPaths()
		case fyne.KeyF:
			b.focus(b.search)
		case fyne.KeyL:
			b.enterPath()
		}
	}
}

type browserTheme struct{ fyne.Theme }

func (t browserTheme) Color(n fyne.ThemeColorName, v fyne.ThemeVariant) color.Color {
	if n == theme.ColorNameSelection {
		return t.Theme.Color(panelSelectionColor, v)
	}
	if n == theme.ColorNameHover {
		return t.Theme.Color(fileListHoverColor, v)
	}
	return t.Theme.Color(n, v)
}

type browserRow struct {
	mod  fyne.KeyModifier
	drag *browserEntry
	last fyne.Position
	widget.BaseWidget
	browser      *fileBrowser
	index        int
	name, detail *widget.Label
	icon         *widget.Icon
	open         *widget.Button
	bg           *canvas.Rectangle
}

func newBrowserRow(b *fileBrowser) *browserRow {
	r := &browserRow{browser: b, index: -1, name: newPathLabel(""), detail: widget.NewLabel(""), icon: widget.NewIcon(theme.FileIcon()), bg: canvas.NewRectangle(color.Transparent)}
	r.name.Selectable = false
	r.detail.TextStyle.Monospace = true
	r.open = widget.NewButtonWithIcon("Open", theme.NavigateNextIcon(), func() { b.open(r.index) })
	r.open.IconPlacement = widget.ButtonIconTrailingText
	r.open.Importance = widget.LowImportance
	r.ExtendBaseWidget(r)
	return r
}
func (r *browserRow) CreateRenderer() fyne.WidgetRenderer {
	return widget.NewSimpleRenderer(container.NewStack(r.bg, fileRowContent(r.name, r.icon, container.NewStack(r.detail, r.open))))
}
func (r *browserRow) bind(i int) {
	b := r.browser
	e := b.visible[i]
	r.index = i
	setLabel(r.name, e.name)
	setLabel(r.detail, e.detail)
	if e.dir {
		r.icon.SetResource(theme.FolderIcon())
	} else {
		r.icon.SetResource(theme.FileIcon())
	}
	setToolVisible(r.detail, !e.dir)
	setToolVisible(r.open, e.dir)
	setToolEnabled(r.open, !b.busy)
	r.bg.FillColor = color.Transparent
	if b.dropTarget != "" && path.Join(b.dir, e.name) == b.dropTarget {
		r.bg.FillColor = nxkitThemeColor(fileListDropColor)
	} else if b.chosen[i] {
		r.bg.FillColor = nxkitThemeColor(panelSelectionColor)
	} else if i%2 == 1 {
		r.bg.FillColor = nxkitThemeColor(fileListStripeColor)
	}
	r.bg.Refresh()
}
func (r *browserRow) Tapped(_ *fyne.PointEvent) {
	b := r.browser
	if b.busy || r.index < 0 || r.index >= len(b.visible) {
		return
	}
	b.focus(b.list)
	if r.mod == 0 && len(b.chosen) == 1 && b.selected == r.index && time.Since(b.lastTap) < 400*time.Millisecond || fyne.CurrentDevice().IsMobile() && b.visible[r.index].dir {
		b.lastTap = time.Time{}
		b.open(r.index)
	} else {
		b.lastTap = time.Now()
		b.choose(r.index, r.mod)
		r.mod = 0
	}
}

func (b *fileBrowser) entryAt(pos fyne.Position) (browserEntry, bool) {
	if positionInObject(pos, b.list) {
		y := pos.Y - fyne.CurrentApp().Driver().AbsolutePositionForObject(b.list).Y + b.list.GetScrollOffset()
		i := int(y / b.rowHeight)
		if i >= 0 && i < len(b.visible) {
			return b.visible[i], true
		}
	}
	return browserEntry{}, false
}
func (b *fileBrowser) highlight(target string) {
	if b.dropTarget != target {
		b.dropTarget = target
		b.list.Refresh()
	}
}
func (r *browserRow) Dragged(event *fyne.DragEvent) {
	b := r.browser
	if b.busy || r.index < 0 || r.index >= len(b.visible) {
		return
	}
	if r.drag == nil {
		if !b.chosen[r.index] {
			b.selectIndex(r.index)
		}
		e := b.visible[r.index]
		r.drag = &e
	}
	r.last = event.AbsolutePosition
	if b.onDrag != nil && len(b.chosen) == 1 {
		b.onDrag(*r.drag, r.last, false)
	}
}
func (r *browserRow) DragEnd() {
	if r.drag != nil {
		e := *r.drag
		r.drag = nil
		b := r.browser
		if b.onDrag != nil && len(b.chosen) == 1 {
			b.onDrag(e, r.last, true)
		}
		if !b.busy && len(b.actions) > 0 {
			copy := b.actions[0]
			if !copy.Disabled() && positionInObject(r.last, copy) {
				copy.OnTapped()
			}
		}
	}
}
