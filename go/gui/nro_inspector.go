package gui

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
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
	owner          *nroInspector
	fs             *romfs.RomFs
	content        *fyne.Container
	dir, selected  string
	files          *fileBrowser
	selectionRow   *fyne.Container
	selectionLabel *widget.Label
	back, save     *widget.Button
}

func newNRORomFSBrowser(owner *nroInspector, fs *romfs.RomFs, entries []romfs.Entry) *nroRomFSBrowser {
	b := &nroRomFSBrowser{owner: owner, fs: fs}

	b.selectionLabel = newPathLabel("")

	b.back = widget.NewButtonWithIcon("App details", theme.NavigateBackIcon(), func() {
		owner.showSummary()
		owner.refresh()
	})
	b.save = widget.NewButtonWithIcon("Copy to computer…", theme.DocumentSaveIcon(), b.saveCopy)
	b.save.Importance = widget.HighImportance
	b.files = newFileBrowser(6, b.openDir)
	b.files.multi = owner.deps.chooseFolder != nil
	b.files.actions = []*widget.Button{b.save}
	b.files.onSelect = func(e browserEntry) {
		b.selected = ""
		if e.index >= 0 && (!e.dir || b.files.multi) {
			b.selected = path.Join(b.dir, e.name)
			b.selectionLabel.SetText(b.selected)
			if len(b.files.chosen) > 1 {
				b.selectionLabel.SetText(fmt.Sprintf("%d items", len(b.files.chosen)))
			}
		}
		b.refreshControls()
	}
	b.files.onOpen = func(browserEntry) {
		if owner.deps.saveFile != nil {
			b.saveCopy()
		}
	}
	b.selectionRow = container.NewBorder(nil, nil, nil, b.save, b.selectionLabel)
	b.content = newSectionPanel(container.New(layout.NewCustomPaddedVBoxLayout(controlGap),
		container.NewBorder(nil, nil, nil, b.back, newSectionHeading("RomFS")), b.files.content, b.selectionRow))
	b.showDir("/", entries)
	return b
}

func (b *nroRomFSBrowser) showDir(dir string, entries []romfs.Entry) {
	b.dir = dir
	rows := make([]browserEntry, len(entries))
	for i, e := range entries {
		rows[i] = browserEntry{name: e.Name, dir: e.IsDir, size: int64(e.Size), detail: formatBytes(int64(e.Size))}
	}
	b.files.show(dir, rows)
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
	items, src := b.files.selection(), b.dir
	if len(items) > 1 || len(items) == 1 && items[0].dir {
		b.owner.deps.chooseFolder("Choose where to extract the selection", func(parent string) {
			if parent == "" || b.owner.browser != b {
				return
			}
			b.owner.run("Extracting RomFS…", func() func() {
				dir, err := exportBrowserTree(context.Background(), parent, src, items, func(name string) ([]browserEntry, error) {
					entries, err := b.fs.ReadDir(name)
					var rows []browserEntry
					for _, e := range entries {
						rows = append(rows, browserEntry{name: e.Name, dir: e.IsDir})
					}
					return rows, err
				}, func(_ browserEntry, src, dst string) error { return info.saveRomFSFile(src, dst) })
				return func() {
					if err != nil {
						b.owner.setStatus(err.Error())
					} else {
						b.owner.setStatus("Extracted to " + dir)
					}
				}
			})
		})
		return
	}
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
	b.files.setBusy(b.owner.busy)
	setToolEnabled(b.save, b.selected != "" && !b.owner.busy)
	setToolVisible(b.save, b.owner.deps.saveFile != nil)
	setToolVisible(b.selectionRow, b.selected != "")
}
