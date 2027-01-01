package gui

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"

	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/acheronfail/nxkit/lib/keys"
	"github.com/acheronfail/nxkit/lib/packagefile"
	"github.com/acheronfail/nxkit/lib/switchlink"
)

const allPackagePartitions = "All partitions"

type packageInspector struct {
	deps toolsTabDependencies
	pane *fileToolPane
	path string

	image      *packagefile.Image
	metadata   packagefile.Metadata
	loadedKeys *keys.Keys
	visible    []packagefile.Entry
	selected   int

	partitions *widget.Select
	files      *fileBrowser
}

func newPackageInspector(deps toolsTabDependencies, install *fileToolPane) *fileToolPane {
	v := &packageInspector{deps: deps, selected: -1, pane: &fileToolPane{
		title: "Inspect package", description: "Browse, extract, and verify NSP, NSZ, XCI, and XCZ packages.",
	}}
	pane := v.pane
	extensions := append(slices.Clone(switchlink.Extensions), ".00")
	filters := []nativeFileFilter{extensionFilter("Switch packages or first parts", extensions...)}
	source := newWrappingPathLabel("")
	sizes, titles, warnings := toolText(""), toolText(""), toolText("")
	status, setStatus := newActivityStatus(toolText(""))
	hashes, comparison := toolText(""), toolText("")
	v.partitions = widget.NewSelect(nil, func(string) { v.filter() })
	v.files = newFileBrowser(6, nil)
	v.files.onSelect = func(e browserEntry) { v.selected = e.index; pane.refresh() }

	run := func(label, name string, work func(context.Context) (func(), error)) {
		if pane.job.running() {
			return
		}
		ctx, cancel := context.WithCancel(context.Background())
		job := &fileToolJob{phase: toolRunning, inputName: name, progress: label, cancel: cancel}
		pane.job = job
		setStatus(label+"…", true)
		pane.refresh()
		if pane.showFeedback != nil {
			pane.showFeedback()
		}
		runTask(func() {
			defer cancel()
			finish, err := work(ctx)
			deps.updateUI(func() {
				switch {
				case errors.Is(err, context.Canceled):
					job.phase = toolCanceled
					setStatus("Canceled.", false)
				case err != nil:
					job.phase = toolFailed
					setStatus("Couldn’t finish. "+err.Error(), false)
				default:
					job.phase = toolComplete
					setStatus("", false)
					if finish != nil {
						finish()
					}
				}
				pane.refresh()
			})
		})
	}
	pick := func(path string) {
		if path == "" {
			return
		}
		keyset := packageKeys()
		run("Reading package", filepath.Base(path), func(ctx context.Context) (func(), error) {
			image, err := packagefile.Open(path)
			if err != nil {
				return nil, err
			}
			defer image.Close()
			metadata, err := image.ReadMetadata(ctx, keyset)
			if err != nil {
				return nil, err
			}
			return func() {
				v.path, v.image, v.metadata, v.loadedKeys = path, image, metadata, keyset
				v.files.search.SetText("")
				v.partitions.SetOptions(append([]string{allPackagePartitions}, image.Partitions...))
				v.partitions.SetSelected(allPackagePartitions)
				v.filter()
				source.SetText(path)
				sizes.SetText(packageSizeText(image))
				titles.SetText(packageTitlesText(metadata))
				problems := append(slices.Clone(image.Warnings), metadata.Warnings...)
				warnings.SetText(shortPackageReport(problems))
				hashes.SetText("")
				comparison.SetText("")
			}, nil
		})
	}
	dropHint := fileDropCue("Drop a package or split folder here")
	choose := widget.NewButtonWithIcon("Choose package…", theme.FileIcon(), func() {
		deps.chooseFile("Choose package…", filters, pick)
	})
	folder := widget.NewButtonWithIcon("Choose split folder…", theme.FolderOpenIcon(), func() {
		deps.chooseFolder("Choose a split package folder", pick)
	})
	cancel := widget.NewButton("Cancel", func() {
		if job := pane.job; job.running() {
			job.phase = toolCanceling
			job.cancel()
			setStatus("Canceling…", true)
			pane.refresh()
		}
	})
	installButton := widget.NewButtonWithIcon("Add to queue", theme.ContentAddIcon(), func() {
		install.activate()
		install.drop(v.path)
	})
	save := widget.NewButtonWithIcon("Copy to computer…", theme.DocumentSaveIcon(), func() {
		if v.selected < 0 || v.selected >= len(v.visible) {
			return
		}
		path, entry := v.path, v.visible[v.selected]
		if len(v.files.chosen) > 1 {
			items := v.files.selection()
			selected := slices.Clone(v.visible)
			deps.chooseFolder("Choose where to extract the entries", func(parent string) {
				if parent == "" || v.path != path {
					return
				}
				run("Extracting entries", filepath.Base(path), func(ctx context.Context) (func(), error) {
					image, err := packagefile.Open(path)
					if err != nil {
						return nil, err
					}
					defer image.Close()
					var roots []browserEntry
					groups := map[string][]browserEntry{}
					for _, item := range items {
						e := selected[item.index]
						item.name = e.Name
						if e.Partition == "" {
							roots = append(roots, item)
							continue
						}
						if _, exists := groups[e.Partition]; !exists {
							roots = append(roots, browserEntry{name: e.Partition, dir: true})
						}
						groups[e.Partition] = append(groups[e.Partition], item)
					}
					dir, err := exportBrowserTree(ctx, parent, "", roots, func(name string) ([]browserEntry, error) { return groups[name], nil }, func(e browserEntry, _, dst string) error { return image.Export(ctx, selected[e.index], dst) })
					return func() { setStatus("Extracted to "+dir, false) }, err
				})
			})
			return
		}
		deps.saveFile("Save package entry", entry.Name, nil, func(destination string) {
			if destination == "" || v.path != path {
				return
			}
			run("Saving entry", entry.Name, func(ctx context.Context) (func(), error) {
				image, err := packagefile.Open(path)
				if err != nil {
					return nil, err
				}
				defer image.Close()
				err = image.Export(ctx, entry, destination)
				return func() { setStatus("Saved "+filepath.Base(destination), false) }, err
			})
		})
	})
	verify := widget.NewButton("Verify content", func() {
		path, keyset := v.path, packageKeys()
		hashes.SetText("")
		run("Verifying package", v.image.Name, func(ctx context.Context) (func(), error) {
			image, err := packagefile.Open(path)
			if err != nil {
				return nil, err
			}
			defer image.Close()
			metadata, err := image.ReadMetadata(ctx, keyset)
			if err != nil {
				return nil, err
			}
			result, err := image.Verify(ctx, metadata)
			if err != nil {
				return nil, err
			}
			return func() {
				report := shortPackageReport(result.Summary())
				if metadata.EncryptedSkipped > 0 || len(metadata.Warnings) > 0 {
					report += "\nSome title metadata was unavailable."
				}
				hashes.SetText(report)
			}, nil
		})
	})
	compare := widget.NewButton("Compare with original…", func() {
		path := v.path
		deps.chooseFile("Choose the original package", filters, func(reference string) {
			if reference == "" || v.path != path {
				return
			}
			comparison.SetText("")
			run("Comparing SHA-256", v.image.Name, func(ctx context.Context) (func(), error) {
				image, err := packagefile.Open(path)
				if err != nil {
					return nil, err
				}
				defer image.Close()
				match, err := image.CompareSHA256(ctx, reference)
				return func() {
					text := "Whole-file SHA-256 differs from "
					if match {
						text = "Whole-file SHA-256 matches "
					}
					comparison.SetText(text + filepath.Base(reference) + ".")
				}, err
			})
		})
	})
	reload := widget.NewButton("Reload title metadata", func() { pick(v.path) })
	settings := widget.NewButton("Open Settings", deps.openSettings)
	installButton.Importance = widget.HighImportance
	header := container.NewVBox(switchFieldAction(container.NewVBox(source, sizes), container.NewCenter(installButton)), titles, warnings)
	v.files.multi = deps.chooseFolder != nil
	v.files.actions = []*widget.Button{save}
	v.files.onOpen = func(browserEntry) {
		if !save.Disabled() {
			save.OnTapped()
		}
	}
	browser := newSectionPanel(container.NewVBox(v.partitions, v.files.content, switchFooter(save)))
	verification := newSectionPanel(container.NewVBox(
		container.NewGridWithColumns(2, verify, compare), hashes, comparison,
	))
	details := container.New(layout.NewCustomPaddedVBoxLayout(panelGap), newSectionPanel(container.NewVBox(header, reload, settings)), browser, verification)
	body := container.New(layout.NewCustomPaddedVBoxLayout(panelGap),
		newSectionPanel(container.New(layout.NewCustomPaddedVBoxLayout(controlGap), dropHint,
			filePickerButtons(choose, folder), status, cancel)), details,
	)
	pane.toolDropTarget = newToolDropTarget(body, pick)
	pane.onInvalid = func(text string) {
		setStatus(text, pane.job.running())
		pane.refresh()
	}
	pane.refresh = func() {
		loaded, busy := v.image != nil, pane.job.running()
		setToolVisible(dropHint, !loaded && !busy)
		chooseText, importance := "Choose package…", widget.HighImportance
		if loaded {
			chooseText, importance = "Choose another package…", widget.MediumImportance
		}
		if choose.Importance != importance {
			choose.Importance = importance
			choose.Refresh()
		}
		choose.SetText(chooseText)
		setToolEnabled(choose, !busy)
		setToolVisible(folder, deps.chooseFolder != nil)
		setToolEnabled(folder, !busy)
		setToolVisible(cancel, busy)
		setToolEnabled(cancel, busy && pane.job.phase == toolRunning)
		setToolVisible(details, loaded)
		setToolVisible(titles, titles.Text != "")
		setToolVisible(warnings, warnings.Text != "")
		setToolVisible(hashes, hashes.Text != "")
		setToolVisible(comparison, comparison.Text != "")

		setToolVisible(v.partitions, loaded && len(v.image.Partitions) > 0)
		setToolVisible(settings, loaded && deps.openSettings != nil && packageKeys() == nil && v.metadata.EncryptedSkipped > 0)
		setToolVisible(reload, loaded && packageKeys() != nil && packageKeys() != v.loadedKeys)
		setToolEnabled(settings, !busy)
		setToolEnabled(reload, !busy)
		setToolEnabled(v.partitions, !busy)
		v.files.setBusy(busy)
		setToolVisible(save, v.selected >= 0 && deps.saveFile != nil)
		setToolEnabled(save, !busy && v.selected >= 0 && deps.saveFile != nil)
		setToolEnabled(verify, !busy)
		setToolEnabled(compare, !busy)
		setToolEnabled(installButton, !busy)
		if pane.onActivity != nil {
			pane.onActivity()
		}
		if pane.onLayout != nil {
			pane.onLayout()
		}
	}
	pane.refresh()
	return pane
}

func (v *packageInspector) filter() {
	if v.image == nil {
		return
	}
	v.visible = nil
	var entries []browserEntry
	partition := v.partitions.Selected
	for _, e := range v.image.Entries {
		if partition != "" && partition != allPackagePartitions && e.Partition != partition {
			continue
		}
		name := e.Name
		if partition == allPackagePartitions && e.Partition != "" {
			name = e.Partition + "/" + name
		}
		size := formatBytes(e.StoredSize)
		if e.ExpandedSize < 0 {
			size += " → Unknown"
		} else if e.ExpandedSize != e.StoredSize {
			size += " → " + formatBytes(e.ExpandedSize)
		}
		entries = append(entries, browserEntry{name: name, size: e.StoredSize, detail: size})
		v.visible = append(v.visible, e)
	}
	v.files.show("/", entries)
}

func packageKeys() *keys.Keys {
	if state != nil {
		return state.Keys
	}
	return nil
}

func packageSizeText(image *packagefile.Image) string {
	var stored, expanded int64
	known := true
	for _, entry := range image.Entries {
		stored += entry.StoredSize
		if entry.ExpandedSize < 0 || entry.ExpandedSize > math.MaxInt64-expanded {
			known = false
		} else {
			expanded += entry.ExpandedSize
		}
	}
	text := fmt.Sprintf("%s  ·  %s on disk", image.Format, formatBytes(image.Size))
	if !known {
		return text + "  ·  Expanded size unavailable"
	}
	if stored != expanded {
		text += "  ·  " + formatBytes(expanded) + " expanded entries"
	}
	return text
}

func packageTitlesText(metadata packagefile.Metadata) string {
	lines := make([]string, 0, len(metadata.Titles)+1)
	for _, title := range metadata.Titles {
		text := fmt.Sprintf("%s %016X  ·  v%d", title.Kind(), title.TitleID, title.Version)
		if title.RequiredSystemVersion != 0 {
			text += "  ·  Requires Horizon " + title.RequiredSystemVersion.String()
		}
		if title.ApplicationID != 0 && title.ApplicationID != title.TitleID {
			text += fmt.Sprintf("  ·  Base %016X", title.ApplicationID)
		}
		if title.Partition != "" {
			text += "  ·  " + title.Partition
		}
		lines = append(lines, text)
	}
	if metadata.EncryptedSkipped > 0 {
		lines = append(lines, "Add prod.keys in Settings to read encrypted title metadata.")
	}
	return shortPackageReport(lines)
}

func shortPackageReport(lines []string) string {
	const limit = 10
	if len(lines) <= limit {
		return strings.Join(lines, "\n")
	}
	return strings.Join(lines[:limit], "\n") + fmt.Sprintf("\n%d more", len(lines)-limit)
}
