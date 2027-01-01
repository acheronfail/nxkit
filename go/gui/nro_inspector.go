package gui

import (
	"cmp"
	"image/color"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/acheronfail/nxkit/lib/romfs"
)

type nroInspector struct {
	deps                      toolsTabDependencies
	pane                      *fileToolPane
	current                   nroInspection
	busy                      bool
	updateStatus              func(string, bool) bool
	summary, browserSlot      *fyne.Container
	browser                   *nroRomFSBrowser
	choose, browse, forwarder *widget.Button
}

func newNROInspector(deps toolsTabDependencies) *fileToolPane {
	v := &nroInspector{deps: deps, pane: &fileToolPane{
		title: "Inspect NRO", description: "Preview a homebrew app and browse its embedded files.",
	}}
	status, setStatus := newActivityStatus(toolText(""))
	v.updateStatus = setStatus
	v.browserSlot = container.NewStack()
	v.browserSlot.Hide()
	v.choose = widget.NewButtonWithIcon("Choose NRO…", theme.FileIcon(), func() {
		deps.chooseFile("Choose NRO…", []nativeFileFilter{extensionFilter("Homebrew apps", ".nro")}, v.pick)
	})
	v.browse = widget.NewButtonWithIcon("Browse RomFS", theme.FolderOpenIcon(), v.browseRomFS)
	v.browse.Importance = widget.HighImportance
	v.forwarder = widget.NewButton("Use in Forwarder", func() {
		if !deps.useInForwarder(v.current) {
			v.setStatus("Wait for the forwarder to finish, then try again.")
			v.refresh()
		}
	})
	dropHint := fileDropCue("Drop an NRO here")
	icon := canvas.NewImageFromImage(nil)
	icon.FillMode = canvas.ImageFillContain
	iconBox := container.NewGridWrap(fyne.NewSquareSize(80), icon)
	name, author, version, source := newPathLabel(""), toolText(""), newPathLabel(""), newPathLabel("")
	romSize := widget.NewLabel("")
	fileDetails := container.New(layout.NewFormLayout(),
		widget.NewLabel("Title"), name,
		widget.NewLabel("Author"), author,
		widget.NewLabel("Version"), version,
		widget.NewLabel("RomFS"), romSize,
	)
	details := container.NewVBox(subtleRule(), newSectionHeading("App details"),
		container.NewBorder(nil, nil, iconBox, nil, fileDetails), source)
	actions := container.New(layout.NewCustomPaddedHBoxLayout(controlGap), v.browse, v.forwarder)
	v.summary = newSectionPanel(container.New(layout.NewCustomPaddedVBoxLayout(controlGap),
		dropHint, filePickerButtons(v.choose), details, actions))
	body := container.New(layout.NewCustomPaddedVBoxLayout(panelGap), status, v.summary, v.browserSlot)
	v.pane.toolDropTarget = newToolDropTarget(body, v.pick)
	v.pane.onInvalid = func(message string) {
		v.setStatus(message)
		v.refresh()
	}
	v.pane.refresh = func() {
		loaded := v.current.file != nil
		setToolVisible(details, loaded)
		setToolVisible(dropHint, !loaded)
		setToolVisible(v.browse, v.current.romSize > 0)
		canPrefill := deps.useInForwarder != nil && (v.current.icon != nil || v.current.title != "" || v.current.author != "")
		setToolVisible(v.forwarder, canPrefill)
		setToolVisible(actions, v.current.romSize > 0 || canPrefill)
		if loaded {
			v.choose.SetText("Choose another NRO…")
			v.choose.Importance = widget.MediumImportance
			name.SetText(nroMetadataValue(v.current.title))
			author.SetText(nroMetadataValue(v.current.author))
			version.SetText(nroMetadataValue(v.current.version))
			source.SetText(v.current.path)
			romSize.SetText("None embedded")
			if v.current.romSize > 0 {
				romSize.SetText(formatBytes(v.current.romSize))
			}
			icon.Image = v.current.icon
			setToolVisible(iconBox, icon.Image != nil)
			if icon.Image != nil {
				icon.Refresh()
			}
		} else {
			v.choose.Importance = widget.HighImportance
		}
		v.choose.Refresh()
		setToolEnabled(v.choose, !v.busy)
		setToolEnabled(v.browse, !v.busy)
		setToolEnabled(v.forwarder, !v.busy)
		if v.browser != nil {
			v.browser.refreshControls()
		}
		body.Refresh()
		if v.pane.onLayout != nil {
			v.pane.onLayout()
		}
	}
	v.refresh()
	return v.pane
}

func nroMetadataValue(text string) string {
	if text == "" {
		return "Not set"
	}
	return text
}

func (v *nroInspector) setStatus(message string) {
	v.updateStatus(message, v.busy)
}

func (v *nroInspector) refresh() { v.pane.refresh() }

func (v *nroInspector) run(message string, work func() func()) {
	if v.busy {
		return
	}
	v.busy = true
	v.setStatus(message)
	v.refresh()
	if v.pane.showFeedback != nil {
		v.pane.showFeedback()
	}
	runTask(func() {
		finish := work()
		v.deps.updateUI(func() {
			v.busy = false
			v.setStatus("")
			finish()
			v.refresh()
		})
	})
}

func (v *nroInspector) pick(filename string) {
	v.run("Reading "+filepath.Base(filename)+"…", func() func() {
		info, err := inspectNRO(filename)
		return func() {
			if err != nil {
				v.setStatus("Couldn’t inspect the NRO. " + err.Error())
				return
			}
			v.current = info
			v.showSummary()
		}
	})
}

func (v *nroInspector) showSummary() {
	v.browserSlot.Hide()
	v.browserSlot.Objects = nil
	v.browser = nil
	v.summary.Show()
	v.setStatus(strings.Join(v.current.notices, "\n"))
}

func (v *nroInspector) browseRomFS() {
	info := v.current
	v.run("Reading the embedded RomFS…", func() func() {
		input, fs, err := info.openRomFS()
		var entries []romfs.Entry
		if err == nil {
			entries, err = fs.ReadDir("/")
			// Directory navigation uses the parsed metadata. Export reopens the source.
			_ = input.Close()
		}
		return func() {
			if err != nil {
				v.setStatus("Couldn’t browse RomFS. " + err.Error())
				return
			}
			v.browser = newNRORomFSBrowser(v, fs, entries)
			v.browserSlot.Objects = []fyne.CanvasObject{v.browser.content}
			v.summary.Hide()
			v.browserSlot.Show()
		}
	})
}

type nroRomFSBrowser struct {
	owner                            *nroInspector
	fs                               *romfs.RomFs
	content                          *fyne.Container
	entries                          []romfs.Entry
	dir                              string
	selected                         string
	list                             *widget.List
	listPanel, selectionRow          *fyne.Container
	listHeight                       *canvas.Rectangle
	pathLabel, selectionLabel, empty *widget.Label
	back, up, save                   *widget.Button
}

func newNRORomFSBrowser(owner *nroInspector, fs *romfs.RomFs, entries []romfs.Entry) *nroRomFSBrowser {
	b := &nroRomFSBrowser{owner: owner, fs: fs}
	b.pathLabel = newPathLabel("/")
	b.selectionLabel = newPathLabel("")
	b.empty = toolText("This folder is empty.")
	b.back = widget.NewButtonWithIcon("App details", theme.NavigateBackIcon(), func() {
		owner.showSummary()
		owner.refresh()
	})
	b.up = widget.NewButtonWithIcon("Up", theme.MoveUpIcon(), func() { b.openDir(path.Dir(b.dir)) })
	b.save = widget.NewButtonWithIcon("Save copy…", theme.DocumentSaveIcon(), b.saveCopy)
	b.save.Importance = widget.HighImportance
	b.list = widget.NewList(func() int { return len(b.entries) },
		func() fyne.CanvasObject { return newRomFSRow() },
		func(id widget.ListItemID, object fyne.CanvasObject) { object.(*romFSRow).setEntry(b.entries[id]) },
	)
	b.list.HideSeparators = true
	b.list.OnSelected = func(id widget.ListItemID) {
		if owner.busy {
			b.list.Unselect(id)
			return
		}
		entry := b.entries[id]
		fullPath := path.Join(b.dir, entry.Name)
		if entry.IsDir {
			b.list.Unselect(id)
			b.openDir(fullPath)
			return
		}
		b.selected = fullPath
		b.selectionLabel.SetText(fullPath)
		owner.setStatus("")
		owner.refresh()
	}
	b.list.OnUnselected = func(widget.ListItemID) {
		b.selected = ""
		b.refreshControls()
	}
	b.listHeight = canvas.NewRectangle(color.Transparent)
	list := container.NewStack(b.listHeight, container.NewThemeOverride(b.list, romFSListTheme{theme.Current()}))
	b.listPanel = newFileListFrame(list)
	toolbar := container.NewBorder(nil, nil, b.up, nil, b.pathLabel)
	b.selectionRow = container.NewBorder(nil, nil, nil, b.save, b.selectionLabel)
	b.content = newSectionPanel(container.New(layout.NewCustomPaddedVBoxLayout(controlGap),
		container.NewBorder(nil, nil, nil, b.back, newSectionHeading("RomFS")), toolbar, b.listPanel, b.empty, b.selectionRow))
	b.showDir("/", entries)
	return b
}

type romFSListTheme struct{ fyne.Theme }

func (t romFSListTheme) Color(name fyne.ThemeColorName, variant fyne.ThemeVariant) color.Color {
	switch name {
	case theme.ColorNameSelection:
		return t.Theme.Color(panelSelectionColor, variant)
	case theme.ColorNameHover:
		return t.Theme.Color(fileListHoverColor, variant)
	default:
		return t.Theme.Color(name, variant)
	}
}

func (b *nroRomFSBrowser) showDir(dir string, entries []romfs.Entry) {
	slices.SortFunc(entries, func(a, b romfs.Entry) int {
		if a.IsDir != b.IsDir {
			if a.IsDir {
				return -1
			}
			return 1
		}
		return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	b.list.UnselectAll()
	b.dir, b.entries, b.selected = dir, entries, ""
	b.pathLabel.SetText(dir)
	b.listHeight.SetMinSize(fyne.NewSize(0, float32(min(len(entries), 5))*(fileRowHeight+theme.Padding())))
	setToolVisible(b.listPanel, len(entries) > 0)
	setToolVisible(b.empty, len(entries) == 0)
	b.list.Refresh()
	b.list.ScrollToTop()
	b.refreshControls()
}

func (b *nroRomFSBrowser) openDir(dir string) {
	if dir == b.dir {
		return
	}
	b.owner.run("Reading "+dir+"…", func() func() {
		entries, err := b.fs.ReadDir(dir)
		return func() {
			if err != nil {
				b.owner.setStatus("Couldn’t open the RomFS folder. " + err.Error())
				return
			}
			b.showDir(dir, entries)
		}
	})
}

func (b *nroRomFSBrowser) saveCopy() {
	if b.owner.busy || b.selected == "" || b.owner.deps.saveFile == nil {
		return
	}
	selected, info := b.selected, b.owner.current
	b.owner.deps.saveFile("Save a copy from RomFS", path.Base(selected), nil, func(destination string) {
		if destination == "" || b.owner.browser != b {
			return
		}
		b.owner.run("Saving "+path.Base(selected)+"…", func() func() {
			err := info.saveRomFSFile(selected, destination)
			return func() {
				if err != nil {
					b.owner.setStatus("Couldn’t save a copy. " + err.Error())
					return
				}
				b.owner.setStatus("Saved " + filepath.Base(destination))
			}
		})
	})
}

func (b *nroRomFSBrowser) refreshControls() {
	setToolEnabled(b.back, !b.owner.busy)
	setToolEnabled(b.up, b.dir != "/" && !b.owner.busy)
	setToolEnabled(b.save, b.selected != "" && !b.owner.busy)
	setToolVisible(b.save, b.owner.deps.saveFile != nil)
	setToolVisible(b.selectionRow, b.selected != "")
}

type romFSRow struct {
	widget.BaseWidget
	name, size *widget.Label
	icon       *widget.Icon
}

func newRomFSRow() *romFSRow {
	name := newPathLabel("")
	name.Selectable = false
	r := &romFSRow{
		name: name,
		size: widget.NewLabelWithStyle("", fyne.TextAlignTrailing, fyne.TextStyle{Monospace: true}),
		icon: widget.NewIcon(theme.FileIcon()),
	}
	r.ExtendBaseWidget(r)
	return r
}

func (r *romFSRow) CreateRenderer() fyne.WidgetRenderer {
	return widget.NewSimpleRenderer(fileRowContent(r.name, r.icon, r.size))
}

func (r *romFSRow) setEntry(entry romfs.Entry) {
	r.name.SetText(entry.Name)
	if entry.IsDir {
		r.icon.SetResource(theme.FolderIcon())
		r.size.SetText("›")
	} else {
		r.icon.SetResource(theme.FileIcon())
		r.size.SetText(formatBytes(int64(entry.Size)))
	}
	r.Refresh()
}
