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
	columns                          []browserColumn
	order                            browserColumn
	desc                             bool
	header                           *fyne.Container
	headings                         map[browserColumn]*widget.Button
	trail                            *container.Scroll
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
	b.header = container.NewStack()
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
	body := container.NewStack(b.height, container.NewThemeOverride(b.list, browserTheme{theme.Current()}))
	b.frame = newFileListFrame(container.NewBorder(container.NewVBox(b.header, subtleRule()), nil, nil, nil, body))
	b.setColumns(byName, byType, bySize)
	b.content = container.New(layout.NewCustomPaddedVBoxLayout(controlGap))
	if navigate != nil {
		b.back = widget.NewButton("Back", func() { b.travel(-1) })
		b.forward = widget.NewButton("Forward", func() { b.travel(1) })
		b.up = widget.NewButtonWithIcon("Up", theme.MoveUpIcon(), func() { b.goTo(path.Dir(b.dir)) })
		b.edit = widget.NewButton("Path…", b.enterPath)
		b.refresh = widget.NewButtonWithIcon("Refresh", theme.ViewRefreshIcon(), func() {
			if b.reload != nil {
				b.reload()
			}
		})
		b.refresh.Hide()
		b.crumbs = container.NewHBox()
		b.trail = container.NewHScroll(b.crumbs)
		b.trail.SetMinSize(fyne.NewSize(55, 34))
		b.content.Add(container.NewBorder(nil, nil, container.NewHBox(b.back, b.forward, b.up), container.NewHBox(b.edit, b.refresh), b.trail))
		b.updateNav()
	}
	b.content.Add(b.search)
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
	b.updateHeadings()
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
		b.trail.ScrollToOffset(fyne.NewPos(max(0, b.crumbs.MinSize().Width-b.trail.Size().Width), 0))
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
	b.sortEntries()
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
	browser                      *fileBrowser
	index                        int
	name, detail, kind, modified *widget.Label
	typeCell, dateCell, sizeCell *fyne.Container
	icon                         *widget.Icon
	open                         *widget.Button
	bg                           *canvas.Rectangle
}

func newBrowserRow(b *fileBrowser) *browserRow {
	r := &browserRow{browser: b, index: -1, name: newPathLabel(""), detail: widget.NewLabel(""), icon: widget.NewIcon(theme.FileIcon()), bg: canvas.NewRectangle(color.Transparent)}
	r.name.Selectable = false
	r.detail.TextStyle.Monospace = true
	r.detail.Alignment = fyne.TextAlignTrailing
	r.detail.Truncation = fyne.TextTruncateEllipsis
	r.kind = widget.NewLabel("")
	r.modified = widget.NewLabel("")
	r.kind.Truncation = fyne.TextTruncateEllipsis
	r.modified.Truncation = fyne.TextTruncateEllipsis
	r.typeCell = browserCell(byType, r.kind)
	r.dateCell = browserCell(byModified, r.modified)
	r.open = widget.NewButtonWithIcon("Open", theme.NavigateNextIcon(), func() { b.open(r.index) })
	r.open.IconPlacement = widget.ButtonIconTrailingText
	r.open.Importance = widget.LowImportance
	r.sizeCell = browserCell(bySize, container.NewStack(r.detail, r.open))
	r.ExtendBaseWidget(r)
	r.syncColumns()
	return r
}
func (r *browserRow) CreateRenderer() fyne.WidgetRenderer {
	return widget.NewSimpleRenderer(container.NewStack(r.bg, fileRowContent(r.name, r.icon, container.NewHBox(r.typeCell, r.dateCell, r.sizeCell))))
}
func (r *browserRow) syncColumns() {
	cols := r.browser.columns
	showDate, showType := slices.Contains(cols, byModified), slices.Contains(cols, byType)
	if r.dateCell.Visible() != showDate || r.typeCell.Visible() != showType {
		setToolVisible(r.dateCell, showDate)
		setToolVisible(r.typeCell, showType)
		if r.index >= 0 {
			r.Refresh()
		}
	}
}

func (r *browserRow) bind(i int) {
	b := r.browser
	e := b.visible[i]
	r.index = i
	setLabel(r.name, e.name)
	setLabel(r.detail, formatBytes(e.size))
	r.syncColumns()
	setLabel(r.kind, e.kind())
	date := "—"
	if e.modified > 0 {
		date = time.Unix(e.modified, 0).Format("02 Jan 2006")
	}
	setLabel(r.modified, date)
	if e.dir {
		r.icon.SetResource(theme.FolderIcon())
	} else {
		r.icon.SetResource(theme.FileIcon())
	}
	setToolVisible(r.detail, !e.dir && slices.Contains(b.columns, bySize))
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
