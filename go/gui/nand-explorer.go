package gui

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/acheronfail/nxkit/lib/fat"
	"github.com/acheronfail/nxkit/lib/fat/backend"
	"github.com/acheronfail/nxkit/lib/fat/fat_auto"
	"github.com/acheronfail/nxkit/lib/keys"
	"github.com/acheronfail/nxkit/lib/nand"
	"github.com/acheronfail/nxkit/lib/xtsn"
	"github.com/diskfs/go-diskfs/partition/gpt"
)

type nxPartitionInfo struct {
	format      string
	bisKeyID    int
	hasBISKeyID bool
	magicOffset int64
	magicBytes  []byte
}

var nxPartitions = map[string]nxPartitionInfo{
	"98109e25-64e2-4c95-8a77-414916f5bceb": {format: "cal0", bisKeyID: 0, hasBISKeyID: true, magicOffset: 0, magicBytes: []byte("CAL0")},
	"f3056aec-5449-494c-9f2c-5fdcb75b6e6e": {format: "fat12", bisKeyID: 0, hasBISKeyID: true, magicOffset: 0x2b, magicBytes: []byte("NO NAME")},
	"5365de36-911b-4bb4-8ff9-aa1ebcd73990": {format: "bcpkg2"},
	"8455717b-bd2b-4162-8454-91695218fc38": {format: "bcpkg2"},
	"8ed6c9a6-9c48-490b-bbeb-001d17a4c0f7": {format: "bcpkg2"},
	"5e99751c-56c9-47cc-aa30-b65039888917": {format: "bcpkg2"},
	"c447d9a2-24b7-468a-98c8-595cd077165a": {format: "bcpkg2"},
	"9586e1a1-3aa2-4c90-91b3-2f4a5195b4d2": {format: "bcpkg2"},
	"a44f9f6b-4ed3-441f-a34a-56aaa136bc6a": {format: "fat32", bisKeyID: 1, hasBISKeyID: true, magicOffset: 0x47, magicBytes: []byte("NO NAME")},
	"acb0cdf0-4f72-432d-aa0d-5388c733b224": {format: "fat32", bisKeyID: 2, hasBISKeyID: true, magicOffset: 0x47, magicBytes: []byte("NO NAME")},
	"2b777f63-e842-47af-94c4-25a7f18b2280": {format: "fat32", bisKeyID: 3, hasBISKeyID: true, magicOffset: 0x47, magicBytes: []byte("NO NAME")},
}

type nandExplorerState struct {
	path       string
	readOnly   bool
	raw        backend.Storage
	table      *gpt.Table
	fs         fat.FileSystem
	part       *gpt.Partition
	nodeCache  map[string][]nandNode
	nodeLookup map[string]nandNode
}

type nandNode struct {
	name  string
	path  string
	size  int64
	isDir bool
}

type nandCopyProgressFunc func(string, int64)

type nandExplorerDependencies struct {
	chooseFolder func(string, func(string))
	chooseFile   func(string, []nativeFileFilter, func(string))
	saveFile     func(string, string, []nativeFileFilter, func(string))
	updateUI     func(func())
}

func NandExplorerTab() fyne.CanvasObject {
	return newNandExplorerTab(nandExplorerDependencies{chooseFolder: chooseNativeDirectory,
		chooseFile: chooseNativeFile,
		saveFile:   saveNativeFile,
		updateUI:   fyne.Do,
	})
}

func newNandExplorerTab(deps nandExplorerDependencies) fyne.CanvasObject {
	var model nandExplorerState
	var operationRunning bool
	var refreshPageControls func()
	content := container.NewStack()
	status, updateStatus := newActivityStatus(toolText(""))
	setStatus := func(text string) {
		updateStatus(text, false)
		content.Refresh()
	}
	setPage := func(page fyne.CanvasObject) {
		content.Objects = []fyne.CanvasObject{page}
		content.Refresh()
	}

	updateControls := func() {
		if refreshPageControls != nil {
			refreshPageControls()
		}
	}
	runOperation := func(pending, failed string, work func() error, done func(error)) {
		if operationRunning {
			return
		}
		operationRunning = true
		updateControls()
		updateStatus(pending, true)
		content.Refresh()
		runTask(func() {
			err := work()
			deps.updateUI(func() {
				operationRunning = false
				updateControls()
				if err != nil {
					setStatus(failed + " " + err.Error())
				} else {
					setStatus("")
				}
				if done != nil {
					done(err)
				}
			})
		})
	}

	var showStart, showPartitions, showFiles func()
	var showInspection func(*gpt.Partition, nandPartitionInspection)
	closeDump := func() {
		if operationRunning || model.raw == nil {
			return
		}
		err := model.raw.Close()
		model = nandExplorerState{}
		showStart()
		if err != nil {
			setStatus("Couldn’t close the dump. " + err.Error())
		}
	}

	openDump := func(filename string, readOnly bool) {
		if model.raw != nil || operationRunning {
			return
		}
		var raw backend.Storage
		var table *gpt.Table
		runOperation("Opening "+filepath.Base(filename)+"…", "Couldn’t open the dump.", func() error {
			var err error
			raw, err = nand.NewDumpBackend(filename, readOnly)
			if err != nil {
				return err
			}
			table, err = gpt.Read(raw, int(nand.SectorSize), int(nand.SectorSize))
			if err != nil {
				_ = raw.Close()
				return fmt.Errorf("couldn’t read the partition table: %w", err)
			}
			return nil
		}, func(err error) {
			if err != nil {
				return
			}
			model = nandExplorerState{path: filename, readOnly: readOnly, raw: raw, table: table}
			showPartitions()
		})
	}

	pickDump := func(readOnly bool) {
		deps.chooseFile("Choose a NAND dump", nil, func(filename string) {
			if readOnly {
				openDump(filename, true)
				return
			}
			confirm := dialog.NewConfirm(
				"Open for editing?",
				filepath.Base(filename)+" can be changed by file operations. Use a backup copy if you need to keep the original.",
				func(ok bool) {
					if ok {
						openDump(filename, false)
					}
				}, mainWindow,
			)
			confirm.SetDismissText("Cancel")
			confirm.SetConfirmText("Open for editing")
			confirm.SetConfirmImportance(widget.DangerImportance)
			confirm.Show()
		})
	}

	openReadOnly := widget.NewButtonWithIcon("Open read-only…", theme.FileIcon(), func() { pickDump(true) })
	openReadOnly.Importance = widget.HighImportance
	openForEditing := widget.NewButton("Open for editing…", func() { pickDump(false) })
	closeButton := widget.NewButton("Close dump", closeDump)

	dumpHeader := func() fyne.CanvasObject {
		name := newPathLabel(filepath.Base(model.path))
		name.TextStyle.Bold = true
		mode := "Read-only"
		icon := theme.VisibilityIcon()
		if !model.readOnly {
			mode = "Editing enabled"
			icon = theme.DocumentCreateIcon()
		}
		fullPath := newPathLabel(model.path)
		return newSectionPanel(container.NewVBox(
			container.NewBorder(nil, nil, nil, container.NewHBox(widget.NewIcon(icon), widget.NewLabel(mode), closeButton), name),
			fullPath, status,
		))
	}

	showStart = func() {
		setStatus("")
		refreshPageControls = func() {
			setToolEnabled(openReadOnly, !operationRunning)
			setToolEnabled(openForEditing, !operationRunning)
		}
		startPanel := newSectionPanel(container.New(layout.NewCustomPaddedVBoxLayout(controlGap),
			fileDropCue("Drop a dump here to open it read-only"),
			filePickerButtons(openReadOnly, openForEditing),
		))
		setPage(container.New(layout.NewCustomPaddedVBoxLayout(panelGap),
			widget.NewRichText(newPageTitleSegment("Open a NAND dump")),
			toolText("For split dumps, choose the first part (00 or .00). Keep all parts in one folder."),
			startPanel, status,
		))
		updateControls()
		registerWindowDropHandler(windowDropHandlerNAND, func(position fyne.Position, uris []fyne.URI) {
			if operationRunning || model.raw != nil || !positionInObject(position, content) {
				return
			}
			if len(uris) != 1 || uris[0] == nil || uris[0].Scheme() != "file" {
				setStatus("Drop one local NAND dump or the first split part (00 or .00).")
				return
			}
			openDump(uris[0].Path(), true)
		})
	}

	showPartitions = func() {
		model.part = nil
		model.fs = nil
		model.invalidateAll()
		registerWindowDropHandler(windowDropHandlerNAND, nil)
		var partitionButtons []*widget.Button
		partitions := container.New(layout.NewCustomPaddedVBoxLayout(controlGap))
		other := container.NewVBox()
		for _, part := range model.table.Partitions {
			if part == nil {
				continue
			}
			info := nxPartitionInfoFor(part)
			if !isMountablePartition(info) {
				if info.format != "cal0" && info.format != "bcpkg2" {
					other.Add(newNandPartitionRow(part.Name, formatBytes(int64(part.Size)), nil))
					continue
				}
				inspect := widget.NewButton("Inspect", func() {
					keyset := state.Keys
					var inspection nandPartitionInspection
					runOperation("Inspecting "+part.Name+"…", "Couldn’t inspect "+part.Name+".", func() error {
						var err error
						inspection, err = inspectNandPartition(model.raw, part, keyset)
						return err
					}, func(err error) {
						if err == nil {
							showInspection(part, inspection)
						}
					})
				})
				partitionButtons = append(partitionButtons, inspect)
				description := strings.ToUpper(info.format) + "  ·  " + formatBytes(int64(part.Size))
				other.Add(newNandPartitionRow(part.Name, description, inspect))
				continue
			}
			browse := widget.NewButton("Browse", func() {
				keyset := state.Keys
				var fs fat.FileSystem
				runOperation("Opening "+part.Name+"…", "Couldn’t browse "+part.Name+".", func() error {
					var err error
					fs, err = openNandPartition(model.raw, part, keyset)
					return err
				}, func(err error) {
					if err == nil {
						model.fs = fs
						model.part = part
						showFiles()
					}
				})
			})
			description := strings.ToUpper(info.format) + "  ·  " + formatBytes(int64(part.Size))
			partitions.Add(newSectionPanel(newNandPartitionRow(part.Name, description, browse)))
			partitionButtons = append(partitionButtons, browse)
		}
		if len(partitions.Objects) == 0 {
			partitions.Add(toolText("This dump has no browsable partitions."))
		}
		if len(other.Objects) > 0 {
			partitions.Add(widget.NewAccordion(widget.NewAccordionItem("Other partitions", other)))
		}

		verify := widget.NewButton("Verify partition table", func() {
			runOperation("Verifying the partition table…", "Partition table verification failed.", func() error {
				diskStat, err := model.raw.Stat()
				if err != nil {
					return err
				}
				return model.table.Verify(model.raw, uint64(diskStat.Size()))
			}, func(err error) {
				if err == nil {
					setStatus("Partition table is valid.")
				}
			})
		})
		repair := widget.NewButton("Repair partition table…", func() {
			confirm := dialog.NewConfirm(
				"Repair partition table",
				"This rewrites the primary and backup partition tables. Continue only if you have a NAND backup.",
				func(ok bool) {
					if !ok {
						return
					}
					var table *gpt.Table
					runOperation("Repairing the partition table…", "Partition table repair failed.", func() error {
						var err error
						table, err = model.repairPartitionTable()
						return err
					}, func(err error) {
						if err == nil {
							model.table = table
							showPartitions()
							setStatus("Partition table repaired.")
						}
					})
				}, mainWindow,
			)
			confirm.SetDismissText("Cancel")
			confirm.SetConfirmText("Repair")
			confirm.SetConfirmImportance(widget.DangerImportance)
			confirm.Show()
		})
		repair.Importance = widget.DangerImportance
		if model.readOnly {
			repair.Hide()
		}
		refreshPageControls = func() {
			for _, button := range partitionButtons {
				setToolEnabled(button, !operationRunning)
			}
			setToolEnabled(closeButton, !operationRunning)
			setToolEnabled(verify, !operationRunning)
			setToolEnabled(repair, !operationRunning)
		}
		setPage(container.NewBorder(
			container.New(layout.NewCustomPaddedVBoxLayout(controlGap), dumpHeader(), container.NewBorder(nil, nil, nil,
				container.NewHBox(verify, repair), newSectionHeading("Partitions"))),
			nil, nil, nil, container.NewVScroll(
				container.New(layout.NewCustomPaddedLayout(1, 1, 2, 7), partitions)),
		))
		updateControls()
	}

	showInspection = func(part *gpt.Partition, inspection nandPartitionInspection) {
		back := widget.NewButtonWithIcon("Partitions", theme.NavigateBackIcon(), showPartitions)
		var page fyne.CanvasObject
		buttons := []*widget.Button{back, closeButton}
		stem := filepath.Base(part.Name)
		if !filepath.IsLocal(stem) || stem == "." {
			stem = fmt.Sprintf("partition-%d", part.Index)
		}
		export := func(label, filename string, source *io.SectionReader) *widget.Button {
			button := widget.NewButton(label+"…", func() {
				deps.saveFile(label, filename, nil, func(destination string) {
					if content.Objects[0] != page {
						return
					}
					runOperation("Exporting "+part.Name+"…", "Export failed.", func() error {
						return exportNandPartition(model.raw, source, destination)
					}, func(err error) {
						if err == nil {
							setStatus("Saved " + destination)
						}
					})
				})
			})
			buttons = append(buttons, button)
			return button
		}
		restore := func(label string, wholePartition bool) *widget.Button {
			button := widget.NewButton(label+"…", func() {
				deps.chooseFile(label, nil, func(source string) {
					if content.Objects[0] != page || operationRunning {
						return
					}
					message := fmt.Sprintf("Use %s to overwrite data in %s in the open dump? Use a backup made for this partition on the same console.", filepath.Base(source), part.Name)
					if wholePartition && inspection.imageLabel == "CAL0" {
						message += " The raw backup must use the same on-disk encryption as the dump."
					}
					confirm := dialog.NewConfirm(label, message, func(ok bool) {
						if !ok || content.Objects[0] != page || model.readOnly {
							return
						}
						keyset := state.Keys
						var updated nandPartitionInspection
						var inspectionErr error
						runOperation("Restoring "+part.Name+"…", "Restore failed.", func() error {
							if err := restoreNandPartition(model.raw, part, keyset, source, wholePartition); err != nil {
								return err
							}
							updated, inspectionErr = inspectNandPartition(model.raw, part, keyset)
							return nil
						}, func(err error) {
							if err != nil {
								return
							}
							if inspectionErr != nil {
								setStatus("Restored " + part.Name + ". Couldn’t refresh inspection. " + inspectionErr.Error())
								return
							}
							showInspection(part, updated)
							setStatus("Restored " + part.Name + ".")
						})
					}, mainWindow)
					confirm.SetDismissText("Cancel")
					confirm.SetConfirmText("Restore")
					confirm.SetConfirmImportance(widget.DangerImportance)
					confirm.Show()
				})
			})
			button.Importance = widget.DangerImportance
			buttons = append(buttons, button)
			return button
		}

		rawActions := container.NewHBox(export("Export raw partition", stem+".bin", inspection.raw))
		imageActions := container.NewHBox()
		if inspection.image != nil {
			imageActions.Add(export("Export "+inspection.imageLabel, stem+"."+inspection.imageSuffix+".bin", inspection.image))
		}
		if !model.readOnly {
			rawActions.Add(restore("Restore raw partition", true))
			imageActions.Add(restore("Restore "+inspection.imageLabel, false))
		}
		_, start, size := inspection.raw.Outer()
		overview := nandInspectionSection{title: "Partition", fields: []nandInspectionField{
			{"Format", strings.ToUpper(nxPartitionInfoFor(part).format)},
			{"Size", nandInspectionSize(size)},
			{"Offset in dump", fmt.Sprintf("0x%X", start)},
			{"LBA range", fmt.Sprintf("%d – %d", part.Start, part.End)},
			{"Type GUID", string(part.Type)},
		}}
		details := container.New(layout.NewCustomPaddedVBoxLayout(panelGap))
		for _, section := range inspection.sections {
			details.Add(newNandInspectionPanel(section))
		}
		filesTitle := "Export and restore"
		if model.readOnly {
			filesTitle = "Export"
		}
		files := container.NewVBox(newSectionHeading(filesTitle), rawActions)
		if len(imageActions.Objects) > 0 {
			files.Add(imageActions)
		}
		if inspection.imageLabel == "CAL0" {
			files.Add(toolText("CAL0 exports can contain console-specific identifiers and credentials."))
		}
		details.Add(newSectionPanel(files))
		details.Add(newNandInspectionPanel(overview))
		refreshPageControls = func() {
			for _, button := range buttons {
				setToolEnabled(button, !operationRunning)
			}
		}
		top := container.NewVBox(dumpHeader(), container.NewBorder(nil, nil, back, nil, newNandPartitionName(part.Name)))
		page = container.NewBorder(top, nil, nil, nil, container.NewVScroll(
			container.New(layout.NewCustomPaddedLayout(1, 1, 2, 7), details)))
		setPage(page)
		updateControls()
	}

	showFiles = func() {
		currentDir := "/"
		var files *fileBrowser
		var nodes []nandNode
		var selected nandNode
		var refreshRows func() error
		var actions *fyne.Container
		var dragPopup *widget.PopUp
		var dragPopupIcon *widget.Icon
		var dragPopupLabel *widget.Label
		selection := widget.NewLabel("Select a file to copy it to your computer.")
		selection.Truncation = fyne.TextTruncateEllipsis
		selection.Selectable = true

		selectNode := func(node nandNode) {
			selected = node
			selection.TextStyle.Monospace = node.path != ""
			switch {
			case len(files.chosen) > 1:
				selection.SetText(fmt.Sprintf("%d items selected", len(files.chosen)))
			case node.path == "":
				selection.SetText("Select a file to copy it to your computer.")
			case node.isDir:
				selection.SetText(node.name + "  ·  Folder")
			default:
				selection.SetText(node.name + "  ·  " + formatBytes(node.size))
			}
			updateControls()
		}
		navigate := func(next string) {
			if operationRunning || next == currentDir {
				return
			}
			// Read the destination before changing the folder shown in the UI.
			if _, err := model.children(next); err != nil {
				setStatus("Couldn’t open the folder. " + err.Error())
				return
			}
			currentDir = next

			selectNode(nandNode{})
			_ = refreshRows()

			setStatus("")
		}

		files = newFileBrowser(7, navigate)
		fileList := files.list
		files.onSelect = func(e browserEntry) {
			if e.index < 0 {
				selectNode(nandNode{})
			} else {
				selectNode(nodes[e.index])
			}
		}
		targetAt := func(position fyne.Position, source string) string {
			if currentDir != "/" && positionInObject(position, files.up) {
				return path.Dir(currentDir)
			}
			if e, ok := files.entryAt(position); ok && e.dir {
				target := path.Join(currentDir, e.name)
				if source == "" || !isSameOrDescendantNandPath(target, source) {
					return target
				}
			}
			return ""
		}
		dragMove := func(source string, position fyne.Position) {
			if operationRunning {
				return
			}
			files.highlight(targetAt(position, source))
			if dragPopup == nil {
				c := fyne.CurrentApp().Driver().CanvasForObject(fileList)
				if c == nil {
					return
				}
				dragPopupIcon = widget.NewIcon(theme.FileIcon())
				dragPopupLabel = widget.NewLabelWithStyle("", fyne.TextAlignLeading, fyne.TextStyle{Monospace: true})
				dragPopup = widget.NewPopUp(newNandDragPreview(dragPopupIcon, dragPopupLabel), c)
			}
			icon := theme.FileIcon()
			if model.nodeLookup[source].isDir {
				icon = theme.FolderIcon()
			}
			dragPopupIcon.SetResource(icon)
			dragPopupLabel.SetText(truncateNandDragPreviewName(path.Base(source)))
			dragPopup.ShowAtPosition(position.Add(fyne.NewPos(14, 14)))
		}
		redrawAfterChange := func() {
			model.invalidateAll()
			if err := refreshRows(); err != nil {
				setStatus("Couldn’t refresh the folder. " + err.Error())
			}
		}
		dragEnd := func(source string, position fyne.Position) {
			if dragPopup != nil {
				dragPopup.Hide()
			}
			files.highlight("")
			if model.readOnly || operationRunning {
				return
			}
			target := targetAt(position, source)
			if target == "" {
				return
			}
			runOperation("Moving "+path.Base(source)+"…", "Couldn’t move the entry.", func() error {
				return model.moveEntry(source, target)
			}, func(err error) {
				if err == nil {
					selectNode(nandNode{})
					redrawAfterChange()
				}
			})
		}

		refreshRows = func() error {
			children, err := model.children(currentDir)
			if err != nil {
				return err
			}
			nodes = children
			entries := make([]browserEntry, len(nodes))
			for i, n := range nodes {
				entries[i] = browserEntry{name: n.name, dir: n.isDir, size: n.size, detail: formatBytes(n.size)}
			}
			files.show(currentDir, entries)
			setToolVisible(selection, len(children) != 0)
			setToolVisible(actions, !model.readOnly || len(children) != 0)
			updateControls()
			return nil
		}

		files.reload = redrawAfterChange
		if !model.readOnly {
			files.onDrag = func(e browserEntry, pos fyne.Position, done bool) {
				source := path.Join(currentDir, e.name)
				if done {
					dragEnd(source, pos)
				} else {
					dragMove(source, pos)
				}
			}
		}
		copyProgress := widget.NewProgressBar()
		copyProgress.Hide()
		copyIn := func(folder string, files []string) {
			if model.readOnly || operationRunning {
				return
			}
			copyProgress.SetValue(0)
			copyProgress.Show()
			runOperation("Preparing to copy into "+folder+"…", "Couldn’t copy into the dump.", func() error {
				total, err := countHostCopyBytes(files)
				if err != nil {
					return err
				}
				var copied int64
				for _, filename := range files {
					if err := model.copyPathInWithProgress(folder, filename, func(name string, size int64) {
						copied += size
						done := copied
						deps.updateUI(func() {
							copyProgress.SetValue(float64(done) / float64(max(1, total)))
							if updateStatus("Copying "+filepath.Base(name)+" into "+folder+"…", false) {
								content.Refresh()
							}
						})
					}); err != nil {
						return err
					}
				}
				return nil
			}, func(err error) {
				copyProgress.Hide()
				redrawAfterChange()
				if err == nil {
					setStatus("Copied into " + folder + ".")
				} else {
					content.Refresh()
				}
			})
		}

		export := widget.NewButton("Copy to computer…", func() {
			node := selected
			part := model.part
			opened := model.raw
			if operationRunning || node.path == "" {
				return
			}
			items, src := files.selection(), currentDir
			if len(items) > 1 || node.isDir {
				if deps.chooseFolder == nil {
					return
				}
				deps.chooseFolder("Choose where to extract the selection", func(parent string) {
					if parent == "" || opened != model.raw || part != model.part || operationRunning {
						return
					}
					var dest string
					runOperation("Extracting selection…", "Couldn’t copy the selection.", func() error {
						var err error
						dest, err = exportBrowserTree(context.Background(), parent, src, items, func(dir string) ([]browserEntry, error) {
							children, err := model.children(dir)
							var rows []browserEntry
							for _, n := range children {
								rows = append(rows, browserEntry{name: n.name, dir: n.isDir})
							}
							return rows, err
						}, func(_ browserEntry, src, dst string) error { return model.copyFileOut(src, dst) })
						return err
					}, func(err error) {
						if err == nil {
							setStatus("Extracted to " + dest)
						}
					})
				})
				return
			}
			deps.saveFile("Save a copy from the dump", node.name, nil, func(destination string) {
				if model.raw != opened || model.part != part {
					return
				}
				runOperation("Saving "+node.name+"…", "Couldn’t save a copy.", func() error {
					return model.copyFileOut(node.path, destination)
				}, func(err error) {
					if err == nil {
						setStatus("Saved " + destination)
					}
				})
			})
		})
		export.Importance = widget.HighImportance
		files.multi = deps.chooseFolder != nil
		files.onOpen = func(browserEntry) {
			if !export.Disabled() {
				export.OnTapped()
			}
		}
		actions = container.New(layout.NewRowWrapLayout(), export)
		var importButton, newFolder, deleteButton *widget.Button
		if !model.readOnly {
			importButton = widget.NewButton("Copy file in…", func() {
				folder, part, opened := currentDir, model.part, model.raw
				deps.chooseFile("Choose a file to copy into the dump", nil, func(filename string) {
					if model.part == part && model.raw == opened {
						copyIn(folder, []string{filename})
					}
				})
			})
			newFolder = widget.NewButton("New folder…", func() {
				folder := currentDir
				entry := widget.NewEntry()
				entry.SetPlaceHolder("Folder name")
				dialog.ShowForm("New folder", "Create", "Cancel", []*widget.FormItem{widget.NewFormItem("Name", entry)}, func(ok bool) {
					if !ok {
						return
					}
					name := strings.TrimSpace(entry.Text)
					if err := validateNandChildName(name); err != nil {
						setStatus(err.Error())
						return
					}
					runOperation("Creating "+name+"…", "Couldn’t create the folder.", func() error {
						return model.createDirectory(folder, name)
					}, func(err error) {
						if err == nil {
							redrawAfterChange()
						}
					})
				}, mainWindow)
			})
			deleteButton = widget.NewButton("Delete…", func() {
				node := selected
				if node.path == "" {
					return
				}
				dialog.ShowConfirm("Delete entry", "Delete "+node.path+" from the dump?", func(ok bool) {
					if ok {
						runOperation("Deleting "+node.name+"…", "Couldn’t delete the entry.", func() error {
							return model.delete(node.path)
						}, func(err error) {
							if err == nil {
								selectNode(nandNode{})
								redrawAfterChange()
							}
						})
					}
				}, mainWindow)
			})
			deleteButton.Importance = widget.DangerImportance
			actions.Add(importButton)
			actions.Add(newFolder)
			actions.Add(deleteButton)
		}

		files.actions = []*widget.Button{export, importButton, newFolder, deleteButton}
		back := widget.NewButtonWithIcon("Partitions", theme.NavigateBackIcon(), showPartitions)

		refreshPageControls = func() {
			setToolEnabled(closeButton, !operationRunning)
			setToolEnabled(back, !operationRunning)
			files.setBusy(operationRunning)
			setToolEnabled(export, !operationRunning && selected.path != "" && (!selected.isDir || files.multi))
			if importButton != nil {
				setToolEnabled(importButton, !operationRunning)
				setToolEnabled(newFolder, !operationRunning)
				setToolEnabled(deleteButton, !operationRunning && selected.path != "" && len(files.chosen) == 1)
			}
		}
		top := container.New(layout.NewCustomPaddedVBoxLayout(controlGap),
			dumpHeader(),
			container.NewHBox(back, widget.NewLabelWithStyle(model.part.Name, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})),
		)
		folderPanel := container.NewVScroll(newSectionPanel(files.content))
		bottom := container.NewVBox(selection, actions, copyProgress)
		setPage(container.NewBorder(top, bottom, nil, nil, folderPanel))
		if err := refreshRows(); err != nil {
			setStatus("Couldn’t read the partition root. " + err.Error())
		}
		updateControls()

		if !model.readOnly {
			registerWindowDropHandler(windowDropHandlerNAND, func(position fyne.Position, uris []fyne.URI) {
				if operationRunning || !positionInObject(position, fileList) {
					return
				}
				var files []string
				for _, uri := range uris {
					if uri == nil || uri.Scheme() != "file" {
						setStatus("Drop local files or folders to copy them into the dump.")
						return
					}
					files = append(files, uri.Path())
				}
				if len(files) == 0 {
					return
				}
				folder := currentDir
				if target := targetAt(position, ""); target != "" {
					folder = target
				}
				copyIn(folder, files)
			})
		}
	}

	showStart()
	return content
}

func newNandPartitionName(name string) *widget.Label {
	label := widget.NewLabelWithStyle(name, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	label.Truncation = fyne.TextTruncateEllipsis
	return label
}

func newNandPartitionRow(name, description string, action fyne.CanvasObject) *fyne.Container {
	label := widget.NewLabel(description)
	label.Truncation = fyne.TextTruncateEllipsis
	if action != nil {
		action = container.NewCenter(action)
	}
	return container.NewBorder(nil, nil, nil, action, container.NewVBox(newNandPartitionName(name), label))
}

func newNandInspectionPanel(section nandInspectionSection) *fyne.Container {
	content := container.NewVBox(newSectionHeading(section.title))
	if len(section.fields) > 0 {
		cells := make([]fyne.CanvasObject, 0, 2*len(section.fields))
		for _, field := range section.fields {
			label := widget.NewLabelWithStyle(field.name, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
			value := toolText(field.value)
			value.TextStyle.Monospace = true
			value.Selectable = true
			if field.name == "Expected SHA-256" || field.name == "Type GUID" {
				value = newWrappingPathLabel(field.value)
			}
			cells = append(cells, label, value)
		}
		content.Add(container.New(layout.NewFormLayout(), cells...))
	}
	if section.message != "" {
		content.Add(toolText(section.message))
	}
	return newSectionPanel(content)
}

func (n *nandExplorerState) repairPartitionTable() (*gpt.Table, error) {
	if n.readOnly {
		return nil, fmt.Errorf("open the NAND for editing before repairing the partition table")
	}
	stat, err := n.raw.Stat()
	if err != nil {
		return nil, err
	}
	if stat.Size() < nand.MinimumSwitchGPTSize() {
		return nil, fmt.Errorf("the dump is %s and needs at least %s for a Switch GPT backup", formatBytes(stat.Size()), formatBytes(nand.MinimumSwitchGPTSize()))
	}
	writable, err := n.raw.Writable()
	if err != nil {
		return nil, err
	}
	table := nand.BuildSwitchGPTTable(n.table)
	if err := table.Write(writable, stat.Size()); err != nil {
		return nil, err
	}
	if file, err := n.raw.Sys(); err == nil && file != nil {
		_ = file.Sync()
	}
	table, err = gpt.Read(n.raw, int(nand.SectorSize), int(nand.SectorSize))
	if err != nil {
		return nil, fmt.Errorf("partition table was written but could not be read back: %w", err)
	}
	if err := table.Verify(n.raw, uint64(stat.Size())); err != nil {
		return nil, fmt.Errorf("partition table was written but verification failed: %w", err)
	}
	return table, nil
}

func openNandPartition(raw backend.Storage, part *gpt.Partition, keyset *keys.Keys) (fat.FileSystem, error) {
	if _, err := nand.OpenRawPartition(raw, part); err != nil {
		return nil, err
	}
	partBackend, err := openNandPartitionBackend(raw, part, keyset)
	if err != nil {
		return nil, err
	}
	// The dump stays open while partitions are switched or fail to mount.
	return fat_auto.Open(nandPartitionStorage{partBackend}, int64(part.Start*nand.SectorSize))
}

func openNandPartitionBackend(raw backend.Storage, part *gpt.Partition, keyset *keys.Keys) (*nand.NxPartBackend, error) {
	info := nxPartitionInfoFor(part)
	partBackend := nand.NewNxPartBackend(raw, part.Start*nand.SectorSize, (part.End+1)*nand.SectorSize, 16, nand.SectorSize)
	if !partitionHasMagic(raw, part, info) && info.hasBISKeyID {
		ciphers, err := nandBISCiphers(keyset, info.bisKeyID)
		if err != nil {
			return nil, err
		}
		for _, cipher := range ciphers {
			partBackend.SetCrypto(cipher)
			if partitionBackendHasMagic(partBackend, part, info) {
				return partBackend, nil
			}
		}
		return nil, fmt.Errorf("the partition couldn’t be decrypted with the configured prod.keys")
	}
	return partBackend, nil
}

func nandBISCiphers(keyset *keys.Keys, id int) ([]*xtsn.XtsnCipher, error) {
	if keyset == nil {
		return nil, fmt.Errorf("choose prod.keys in Settings to open this encrypted partition")
	}
	if id >= len(keyset.BisKey) || len(keyset.BisKey[id]) != 32 {
		return nil, fmt.Errorf("prod.keys must contain a 32-byte bis_key_%02d", id)
	}
	key := keyset.BisKey[id]
	standard, err := xtsn.NewBISCipher(key)
	if err != nil {
		return nil, err
	}
	// Older versions of createnand encrypted images with the key halves reversed.
	legacy, err := xtsn.NewXtsnCipher(key[:16], key[16:], 0x4000)
	if err != nil {
		return nil, err
	}
	return []*xtsn.XtsnCipher{standard, legacy}, nil
}

type nandPartitionStorage struct{ backend.Storage }

func (nandPartitionStorage) Close() error { return nil }

func nxPartitionInfoFor(part *gpt.Partition) nxPartitionInfo {
	if part == nil {
		return nxPartitionInfo{format: "unknown"}
	}
	if info, ok := nxPartitions[strings.ToLower(string(part.Type))]; ok {
		return info
	}
	return nxPartitionInfo{format: "unknown"}
}

func isMountablePartition(info nxPartitionInfo) bool {
	return info.format == "fat12" || info.format == "fat32"
}

func newNandDragPreview(icon *widget.Icon, label *widget.Label) fyne.CanvasObject {
	background := canvas.NewRectangle(nxkitThemeColor(fileListDragColor))
	background.StrokeColor = nxkitThemeColor(fileListBorderColor)
	background.CornerRadius = fileRowRadius
	background.StrokeWidth = 1
	content := container.New(layout.NewCustomPaddedHBoxLayout(4), icon, label)
	paddedContent := container.New(layout.NewCustomPaddedLayout(3, 3, 6, 8), content)
	return container.NewMax(background, paddedContent)
}

func countHostCopyBytes(hostPaths []string) (int64, error) {
	total := int64(0)
	for _, hostPath := range hostPaths {
		count, err := countHostCopyPathBytes(hostPath, true)
		if err != nil {
			return 0, err
		}
		total += count
	}
	return total, nil
}

func countHostCopyPathBytes(hostPath string, topLevel bool) (int64, error) {
	info, err := os.Stat(hostPath)
	if err != nil {
		return 0, err
	}
	if !info.IsDir() {
		if !info.Mode().IsRegular() {
			if topLevel {
				return 0, fmt.Errorf("cannot copy non-regular file into NAND: %s", hostPath)
			}
			return 0, nil
		}
		return info.Size(), nil
	}

	total := int64(0)
	entries, err := os.ReadDir(hostPath)
	if err != nil {
		return 0, err
	}
	for _, entry := range entries {
		childCount, err := countHostCopyPathBytes(filepath.Join(hostPath, entry.Name()), false)
		if err != nil {
			return 0, err
		}
		total += childCount
	}
	return total, nil
}

func partitionHasMagic(raw backend.Storage, part *gpt.Partition, info nxPartitionInfo) bool {
	if len(info.magicBytes) == 0 {
		return false
	}
	data := make([]byte, len(info.magicBytes))
	_, err := raw.ReadAt(data, int64(part.Start*512)+info.magicOffset)
	return err == nil && bytes.Equal(data, info.magicBytes)
}

func partitionBackendHasMagic(partBackend backend.Storage, part *gpt.Partition, info nxPartitionInfo) bool {
	if len(info.magicBytes) == 0 {
		return true
	}
	data := make([]byte, len(info.magicBytes))
	_, err := partBackend.ReadAt(data, int64(part.Start*512)+info.magicOffset)
	return err == nil && bytes.Equal(data, info.magicBytes)
}

func (n *nandExplorerState) children(path string) ([]nandNode, error) {
	if children, ok := n.nodeCache[path]; ok {
		return children, nil
	}
	entries, err := n.fs.ReadDir(path)
	if err != nil {
		return nil, err
	}
	children := make([]nandNode, 0, len(entries))
	for _, entry := range entries {
		name := entry.LongName()
		if name == "." || name == ".." {
			continue
		}
		childPath := nandChildPath(path, name)
		node := nandNode{name: name, path: childPath, size: entry.Size(), isDir: entry.IsDir()}
		children = append(children, node)
		n.nodeLookup[childPath] = node
	}
	sort.Slice(children, func(i, j int) bool {
		if children[i].isDir != children[j].isDir {
			return children[i].isDir
		}
		return strings.ToLower(children[i].name) < strings.ToLower(children[j].name)
	})
	n.nodeCache[path] = children
	return children, nil
}

func (n *nandExplorerState) invalidate(path string) {
	delete(n.nodeCache, path)
}

func (n *nandExplorerState) invalidateAll() {
	n.nodeCache = map[string][]nandNode{}
	n.nodeLookup = map[string]nandNode{"/": {name: "/", path: "/", isDir: true}}
}

func (n *nandExplorerState) copyFileOut(pathInNand string, destPath string) error {
	file, err := n.fs.OpenFile(pathInNand, os.O_RDONLY)
	if err != nil {
		return err
	}
	defer file.Close()
	// Check the actual output file before truncating it, including aliases of the dump.
	out, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY, 0666)
	if err != nil {
		return err
	}
	defer out.Close()
	info, err := out.Stat()
	if err != nil {
		return err
	}
	same, err := nand.IsDumpFile(n.raw, info)
	if err != nil {
		return err
	}
	if same {
		return fmt.Errorf("choose a destination outside the open dump and its parts")
	}
	if err := out.Truncate(0); err != nil {
		return err
	}
	buf := make([]byte, 1024*1024)
	var off int64
	for {
		read, err := file.ReadAt(buf, off)
		if read > 0 {
			if _, writeErr := out.Write(buf[:read]); writeErr != nil {
				return writeErr
			}
			off += int64(read)
		}
		if err == io.EOF {
			return out.Close()
		}
		if err != nil {
			return err
		}
	}
}

func (n *nandExplorerState) copyPathIn(dirPathInNand string, hostPath string) error {
	return n.copyPathInWithProgress(dirPathInNand, hostPath, nil)
}

func (n *nandExplorerState) copyPathInWithProgress(dirPathInNand string, hostPath string, progress nandCopyProgressFunc) error {
	inputInfo, err := os.Stat(hostPath)
	if err != nil {
		return err
	}
	if inputInfo.IsDir() {
		return n.copyDirectoryInWithProgress(dirPathInNand, hostPath, progress)
	}
	if !inputInfo.Mode().IsRegular() {
		return fmt.Errorf("cannot copy non-regular file into NAND: %s", hostPath)
	}
	return n.copyFileInWithProgress(dirPathInNand, hostPath, progress)
}

func (n *nandExplorerState) copyDirectoryIn(dirPathInNand string, hostPath string) error {
	return n.copyDirectoryInWithProgress(dirPathInNand, hostPath, nil)
}

func (n *nandExplorerState) copyDirectoryInWithProgress(dirPathInNand string, hostPath string, progress nandCopyProgressFunc) error {
	name := filepath.Base(hostPath)
	if err := validateNandChildName(name); err != nil {
		return err
	}
	targetPath := nandChildPath(dirPathInNand, name)
	if err := n.ensureDirectory(targetPath); err != nil {
		return err
	}
	entries, err := os.ReadDir(hostPath)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		childHostPath := filepath.Join(hostPath, entry.Name())
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.IsDir() {
			if err := n.copyDirectoryInWithProgress(targetPath, childHostPath, progress); err != nil {
				return err
			}
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if err := n.copyFileInWithProgress(targetPath, childHostPath, progress); err != nil {
			return err
		}
	}
	return nil
}

func (n *nandExplorerState) copyFileIn(dirPathInNand string, hostPath string) error {
	return n.copyFileInWithProgress(dirPathInNand, hostPath, nil)
}

func (n *nandExplorerState) copyFileInWithProgress(dirPathInNand string, hostPath string, progress nandCopyProgressFunc) error {
	input, err := os.Open(hostPath)
	if err != nil {
		return err
	}
	defer input.Close()
	inputInfo, err := input.Stat()
	if err != nil {
		return err
	}
	if inputInfo.IsDir() {
		return fmt.Errorf("cannot copy directory into NAND: %s", hostPath)
	}
	targetPath := nandChildPath(dirPathInNand, filepath.Base(hostPath))
	file, err := n.fs.OpenFile(targetPath, os.O_CREATE|os.O_TRUNC|os.O_RDWR)
	if err != nil {
		return err
	}
	defer file.Close()
	buf := make([]byte, 1024*1024)
	var off int64
	for {
		read, readErr := input.Read(buf)
		if read > 0 {
			chunk := buf[:read]
			for len(chunk) > 0 {
				written, writeErr := file.WriteAt(chunk, off)
				if written > 0 {
					off += int64(written)
					chunk = chunk[written:]
					if progress != nil {
						progress(hostPath, int64(written))
					}
				}
				if writeErr != nil {
					return writeErr
				}
				if written == 0 {
					return io.ErrUnexpectedEOF
				}
			}
		}
		if readErr == io.EOF {
			return nil
		}
		if readErr != nil {
			return readErr
		}
	}
}

func (n *nandExplorerState) createDirectory(dirPathInNand string, name string) error {
	if err := validateNandChildName(name); err != nil {
		return err
	}
	return n.ensureDirectory(nandChildPath(dirPathInNand, name))
}

func (n *nandExplorerState) moveEntry(sourcePath string, targetDirPath string) error {
	if sourcePath == "" || sourcePath == "/" {
		return fmt.Errorf("cannot move root directory")
	}
	source, err := n.fs.Stat(sourcePath)
	if err != nil {
		return err
	}
	if targetDirPath != "/" {
		target, err := n.fs.Stat(targetDirPath)
		if err != nil {
			return err
		}
		if !target.IsDir() {
			return fmt.Errorf("drop target is not a directory: %s", targetDirPath)
		}
	}
	if source.IsDir() && isSameOrDescendantNandPath(targetDirPath, sourcePath) {
		return fmt.Errorf("cannot move a directory into itself")
	}

	targetPath := nandChildPath(targetDirPath, path.Base(sourcePath))
	if targetPath == sourcePath {
		return nil
	}
	if _, err := n.fs.Stat(targetPath); err == nil {
		return fmt.Errorf("destination already exists: %s", targetPath)
	}
	return n.fs.Rename(sourcePath, targetPath)
}

func (n *nandExplorerState) ensureDirectory(pathInNand string) error {
	if err := n.fs.Mkdir(pathInNand); err != nil {
		stat, statErr := n.fs.Stat(pathInNand)
		if statErr == nil && stat.IsDir() {
			return nil
		}
		return err
	}
	return nil
}

func validateNandChildName(name string) error {
	if name == "" {
		return fmt.Errorf("folder name is required")
	}
	if name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return fmt.Errorf("folder name cannot contain path separators")
	}
	return nil
}

func nandChildPath(dirPathInNand string, name string) string {
	if dirPathInNand == "" || dirPathInNand == "." || dirPathInNand == "/" {
		return "/" + name
	}
	return path.Join(dirPathInNand, name)
}

func isSameOrDescendantNandPath(path string, parent string) bool {
	if parent == "" || parent == "." {
		parent = "/"
	}
	if path == parent {
		return true
	}
	if parent == "/" {
		return strings.HasPrefix(path, "/")
	}
	return strings.HasPrefix(path, parent+"/")
}

func truncateNandDragPreviewName(name string) string {
	const maxRunes = 80
	runes := []rune(name)
	if len(runes) <= maxRunes {
		return name
	}
	return string(runes[:maxRunes-3]) + "..."
}

func (n *nandExplorerState) delete(pathInNand string) error {
	node, ok := n.nodeLookup[pathInNand]
	if !ok {
		return fmt.Errorf("no selected NAND entry")
	}
	if node.isDir {
		return n.fs.Rmdir(pathInNand)
	}
	return n.fs.Unlink(pathInNand)
}
