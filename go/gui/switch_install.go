package gui

import (
	"fmt"
	"image/color"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/acheronfail/nxkit/lib/switchlink"
)

// Shorten the usual package suffix for display only. The selected path
// and all installation checks continue to use the original file.
var packageSuffix = regexp.MustCompile(`(?i)^(.+?)\s*\[([0-9a-f]{16})\]\s*\[v([0-9]+)\]\.(nsp|nsz|xci|xcz)(?:\.00)?$`)

func installLabels(name string) (title, subtitle, artworkID string) {
	parts := packageSuffix.FindStringSubmatch(name)
	if parts == nil {
		ext := filepath.Ext(strings.TrimSuffix(name, ".00"))
		return name, strings.ToUpper(strings.TrimPrefix(ext, ".")), ""
	}
	id := strings.ToLower(parts[2])
	kind := "v" + parts[3]
	if strings.HasSuffix(id, "800") {
		kind = "Update " + kind
		id = strings.TrimSuffix(id, "800") + "000"
	} else if strings.HasSuffix(id, "000") {
		kind = "Base game · " + kind
	}
	return parts[1], kind + "  ·  " + strings.ToUpper(parts[4]), id
}

func (t *switchTools) installPane(deps toolsTabDependencies) *fileToolPane {
	pane := &fileToolPane{title: "Install titles", description: "Add games, updates or DLC. Files install one at a time, in the order shown."}
	q := &t.installs
	feedback, setFeedback := newSwitchFeedback(pane)
	add := func(paths []string) {
		before := q.head()
		setFeedback(q.add(paths))
		if before != q.head() {
			q.check(deps, t.update)
		}
		t.update()
	}
	choose := widget.NewButtonWithIcon("Add files…", theme.ContentAddIcon(), func() {
		if deps.choosePackages != nil {
			deps.choosePackages(add)
			return
		}
		deps.chooseFile("Add a game or update", []nativeFileFilter{extensionFilter("Switch packages", "nsp", "nsz", "xci", "xcz", "00")}, func(path string) { add([]string{path}) })
	})
	current := toolHeading("")
	current.Wrapping = fyne.TextWrapWord
	current.Selectable = true
	statusText := toolText("")
	statusText.Selectable = true
	status, setStatus := newActivityStatus(statusText)
	progress, cancel := t.installProgress(pane)
	waiting := container.NewVBox()
	waiting.Hide()
	var shown []string
	var locked bool
	change := func(index int, move bool) {
		if index >= len(q.files) || (q.running || q.jobID != 0) && (index == 0 || move && index == 1) {
			return
		}
		before := q.head()
		if move {
			q.files[index-1], q.files[index] = q.files[index], q.files[index-1]
		} else {
			delete(q.sizes, q.files[index])
			q.files = slices.Delete(q.files, index, index+1)
		}
		setFeedback("")
		if q.head() != before {
			q.failure = ""
			q.retry = false
			if len(q.files) == 0 {
				q.completed = 0
			}
			q.check(deps, t.update)
		}
		t.update()
	}
	remove := widget.NewButton("Remove", func() { change(0, false) })
	remove.Importance = widget.LowImportance
	files := toolHeading("")
	pane.action = choose
	hint := toolText("Add NSP, NSZ, XCI or XCZ files in install order.\nFor split files, add only the first part.")
	hint.Alignment = fyne.TextAlignCenter
	hint.Importance = widget.LowImportance
	empty := newSectionPanel(container.NewVBox(fileDropCue("Drop files here"), hint))
	header := container.NewVBox(files, subtleRule())
	artwork := map[*canvas.Image]string{}
	var catalogRev, artworkRev uint64

	makeRow := func(index int, path string, title *widget.Label, actions fyne.CanvasObject) fyne.CanvasObject {
		_, subtitle, id := installLabels(filepath.Base(path))
		metadata := widget.NewLabel(subtitle)
		metadata.Importance = widget.LowImportance
		number := widget.NewLabel(fmt.Sprint(index + q.completed + 1))
		icon := newSwitchTitleImage()
		// Limit requests to a working set smaller than the companion artwork cache.
		if id != "" && index < 64 {
			artwork[icon] = id
		}
		leading := container.NewHBox(container.NewCenter(number), container.NewCenter(icon))
		size := widget.NewLabelWithStyle("", fyne.TextAlignTrailing, fyne.TextStyle{Monospace: true})
		if n, ok := q.sizes[path]; ok {
			size.SetText(progressBytes(uint64(n)))
		}
		actionWidth := canvas.NewRectangle(color.Transparent)
		actionWidth.SetMinSize(fyne.NewSize(120, 1))
		controls := container.NewStack(actionWidth, container.NewHBox(layout.NewSpacer(), actions))
		trailing := container.NewHBox(container.NewCenter(size), container.NewCenter(controls))
		labels := container.NewThemeOverride(container.New(layout.NewCustomPaddedVBoxLayout(0), title, metadata), rowTextTheme{theme.Current()})
		row := container.NewBorder(nil, nil, leading, trailing, labels)
		return container.NewVBox(container.New(layout.NewCustomPaddedLayout(4, 4, 0, 0), row), subtleRule())
	}
	currentRow := container.NewStack(current)
	edit := func(index int, path string) fyne.CanvasObject {
		label, _, _ := installLabels(filepath.Base(path))
		name := toolHeading(label)
		name.Wrapping = fyne.TextWrapWord
		name.Selectable = true
		earlier := widget.NewButtonWithIcon("Up", theme.MoveUpIcon(), func() { change(index, true) })
		earlier.Importance = widget.LowImportance
		setToolVisible(earlier, index > 1 || !locked)
		discard := widget.NewButton("Remove", func() { change(index, false) })
		discard.Importance = widget.LowImportance
		return makeRow(index, path, name, container.NewHBox(earlier, discard))
	}
	destination := widget.NewSelect([]string{"SD card", "Internal storage"}, nil)
	destination.SetSelectedIndex(0)
	destination.OnChanged = func(value string) {
		q.target = "sd"
		if value == "Internal storage" {
			q.target = "nand"
		}
		t.update()
	}
	run := widget.NewButton("Install", func() {
		if !t.snapshot.Connected || t.snapshot.Job.Active() || t.snapshot.Inspection.Pending || q.shortfall(t.snapshot) > 0 {
			return
		}
		q.start(t)
		t.update()
	})
	run.Importance = widget.HighImportance
	note := toolText("")
	destinationRow := container.NewHBox(widget.NewLabel("Install to"), destination)
	capacity := widget.NewProgressBar()
	capacity.TextFormatter = func() string { return "" }
	storage := container.New(toolProgressLayout{}, capacity)
	slot := canvas.NewRectangle(color.Transparent)
	slot.SetMinSize(fyne.NewSize(136, 38))
	meter := container.New(layout.NewCustomPaddedLayout(0, 0, 12, 12), container.NewVBox(layout.NewSpacer(), storage, layout.NewSpacer()))
	footer := container.NewVBox(subtleRule(), container.NewBorder(nil, nil, destinationRow, container.NewStack(slot, run, cancel), meter), note)
	form := container.NewVBox(empty, header, feedback, currentRow, progress, waiting)
	queue := container.NewVScroll(form)
	pane.viewport = queue
	connect := widget.NewButton("Connect…", func() { t.showConnection() })
	body := container.NewBorder(nil, container.NewVBox(container.NewBorder(nil, nil, nil, connect, status), footer), nil, nil, queue)
	pane.toolDropTarget = newToolDropTarget(body, func(path string) { add([]string{path}) })
	pane.onFiles = add
	pane.onInvalid = setFeedback
	pane.refresh = t.update
	var lastLayout string
	t.render = append(t.render, func(s switchlink.Snapshot) {
		job := s.Job
		installing := job.Action == "install" && job.Active()
		busy := installing || q.running || q.jobID != 0
		ready := s.Connected && !s.Job.Active() && !busy
		hasFile := q.head() != ""
		changedRows := locked != busy || !slices.Equal(shown, q.files)
		if changedRows {
			if len(shown) == 0 || q.head() != shown[0] || busy != locked {
				queue.ScrollToTop()
			}
			clear(artwork)
			locked = busy
			shown = slices.Clone(q.files)
			currentRow.Objects = nil
			if hasFile {
				currentRow.Objects = []fyne.CanvasObject{makeRow(0, q.head(), current, remove)}
			} else {
				currentRow.Objects = []fyne.CanvasObject{current}
			}
			currentRow.Refresh()
			waiting.Objects = nil
			for i := 1; i < len(shown); i++ {
				waiting.Objects = append(waiting.Objects, edit(i, shown[i]))
			}
			waiting.Refresh()
			setToolVisible(waiting, len(shown) > 1)
		}
		if changedRows || s.ArtworkRevision != artworkRev || s.CatalogRevision != catalogRev {
			artworkRev, catalogRev = s.ArtworkRevision, s.CatalogRevision
			for icon, id := range artwork {
				t.updateTitleImage(icon, catalogRev, id)
			}
		}
		setToolEnabled(choose, !q.confirmOpen)
		label := "Add files…"
		if busy {
			label = "Queue more…"
		}
		if choose.Text != label {
			choose.SetText(label)
		}
		heading := ""
		name := ""
		if hasFile {
			name = filepath.Base(q.head())
			heading = "Selected file"
			if len(q.files) > 1 {
				heading = fmt.Sprintf("%d files", len(q.files))
				var total int64
				for _, path := range q.files {
					total += q.sizes[path]
				}
				if total > 0 {
					heading += "  ·  " + progressBytes(uint64(total))
				}
			}
			if q.completed > 0 {
				heading = fmt.Sprintf("%d installed  ·  %d remaining", q.completed, len(q.files))
			}
		} else if q.completed > 0 {
			heading = "Installed"
			if q.completed > 1 {
				heading = fmt.Sprintf("%d files installed", q.completed)
			}
			name = q.lastName
		}
		if installing {
			heading = "Installing"
			if len(q.files)+q.completed > 1 {
				heading = fmt.Sprintf("Installing %d of %d", q.completed+1, q.completed+len(q.files))
			}
			name = job.Name
		} else if q.failure != "" {
			heading = "Installation paused"
		}
		done := !hasFile && q.completed > 0
		if done {
			files.Importance = widget.SuccessImportance
		} else {
			files.Importance = widget.MediumImportance
		}
		setLabel(files, heading)
		if done && q.completed > 1 {
			name = ""
		}
		display, _, _ := installLabels(name)
		setLabel(current, display)
		setToolVisible(empty, !hasFile && !done && !installing)
		setToolVisible(header, !empty.Visible())
		if !hasFile {
			choose.Importance = widget.HighImportance
		} else {
			choose.Importance = widget.MediumImportance
		}
		setToolVisible(currentRow, name != "")
		setToolVisible(remove, hasFile && !busy)
		setToolVisible(progress, installing)
		message, busyCheck := "", false
		importance := widget.MediumImportance
		switch {
		case installing:
		case q.failure != "":
			message, importance = q.failure, widget.DangerImportance
		case !s.Connected && hasFile:
			message = "Connect a Switch to install titles."
		case s.Job.Active() && hasFile:
			message = "Waiting for the current Switch task to finish."
		case s.Connected && s.Device.Storage && s.Inspection.Pending:
			message, busyCheck = "Checking available space…", true
		case done:
		case !hasFile:
		case q.checking:
			message, busyCheck = "Checking this file…", true
		default:
			firmware, warn := q.checked.status(s.Device.Firmware)
			switch {
			case warn:
				message, importance = firmware, widget.WarningImportance
			case s.Inspection.Warning != "":
				message = s.Inspection.Warning + ". The Switch will check space during installation."
			case !s.Device.Storage:
				message = "Update Companion to check available space before installing."
			case q.checked.incomplete:
				message = "Couldn’t verify the required system version."
			}
		}
		if statusText.Importance != importance {
			statusText.Importance = importance
			statusText.Refresh()
		}
		changed := setStatus(message, busyCheck)
		setToolVisible(connect, hasFile && !s.Connected && t.showConnection != nil)
		setToolVisible(footer, hasFile || installing)
		setToolVisible(cancel, installing)
		setToolEnabled(destination, !busy)
		setToolVisible(run, hasFile && !installing)
		text := "Install"
		if len(q.files) > 1 {
			text = fmt.Sprintf("Install %d files", len(q.files))
		}
		if q.retry {
			text = "Retry"
			if len(q.files) > 1 {
				text = "Retry and continue"
			}
		}
		if run.Text != text {
			run.SetText(text)
		}
		setToolEnabled(run, ready && hasFile && !q.checking && !s.Inspection.Pending && q.shortfall(s) == 0)
		space, estimate := s.Storage.SD, s.Inspection.SD
		if q.target == "nand" {
			space, estimate = s.Storage.Internal, s.Inspection.Internal
		}
		setToolVisible(storage, !installing && s.Connected && space.Capacity > 0)
		if space.Capacity > 0 {
			capacity.SetValue(1 - float64(space.Free)/float64(space.Capacity))
		}
		hint := installSpaceText(space, estimate, len(q.files) > 1)
		if q.shortfall(s) > 0 {
			note.Importance = widget.DangerImportance
		} else {
			note.Importance = widget.MediumImportance
		}
		setLabel(note, hint)
		setToolVisible(note, s.Connected && s.Device.Storage && !s.Inspection.Pending)
		var activity *fileToolJob
		if busy {
			message, phase, _ := switchJobState(job, s.Connected)
			if !installing {
				message, phase = "Checking next file…", toolRunning
			}
			activity = &fileToolJob{phase: phase, inputName: name, progress: message}
		} else if q.failure != "" {
			activity = &fileToolJob{phase: toolFailed, inputName: name, progress: q.failure}
		}
		pane.setSwitchActivity(activity)
		state := fmt.Sprint(heading, name, hasFile, s.Connected, busy, installing, q.retry, hint, len(q.files))
		if state != lastLayout || changed {
			lastLayout = state
			form.Refresh()
			if pane.onLayout != nil {
				pane.onLayout()
			}
		}
	})
	return pane
}

// Keep the current task in place. More detailed measurements are available
// without inserting a second progress section above the form.
func (t *switchTools) installProgress(pane *fileToolPane) (fyne.CanvasObject, *widget.Button) {
	phase := toolText("")
	cancel := widget.NewButton("Cancel", func() {
		if t.session != nil {
			t.installs.running = false
			t.session.Cancel()
			t.update()
		}
	})
	meter := newSwitchProgressMeter("Progress")
	extra := toolText("")
	extra.Selectable = true
	extra.Wrapping = fyne.TextWrapBreak
	extra.Hide()
	details := widget.NewButton("Transfer details", nil)
	details.Importance = widget.LowImportance
	details.OnTapped = func() {
		if extra.Visible() {
			extra.Hide()
			details.SetText("Transfer details")
		} else {
			extra.Show()
			details.SetText("Hide details")
		}
		if pane.onLayout != nil {
			pane.onLayout()
		}
	}
	progress := container.NewVBox(switchFieldAction(phase, details), meter.view, extra)
	t.render = append(t.render, func(s switchlink.Snapshot) {
		j := s.Job
		if j.Action != "install" || !j.Active() {
			meter.update(0, 0, "", false)
			if extra.Visible() && !t.installs.running {
				extra.Hide()
				details.SetText("Transfer details")
			}
			return
		}
		p := j.Progress
		lines := []string{j.Name}
		if p.Item != "" {
			lines = append(lines, "Current file · "+p.Item)
		}
		if j.Total > 0 {
			lines = append(lines, fmt.Sprintf("File progress · %s of %s", progressBytes(j.Written), progressBytes(j.Total)))
		}
		if p.Reported {
			lines = append(lines, "Elapsed · "+progressDuration(p.Elapsed), "Transfer · "+progressRate(p.ReceiveRate, true), "Processing · "+progressRate(p.Rate, true), "Received · "+progressBytes(p.Received))
		}
		if j.SourceSize > 0 {
			lines = append(lines, "Source size · "+progressBytes(j.SourceSize))
		}
		if p.Capacity > 0 {
			lines = append(lines, fmt.Sprintf("Storage · %s free of %s", progressBytes(p.FreeSpace), progressBytes(p.Capacity)))
		}
		if j.Total > j.Written && p.Rate > 0 {
			lines = append(lines, "Current file remaining · "+progressDuration(1+(j.Total-j.Written-1)/p.Rate))
		}
		setLabel(extra, strings.Join(lines, "\n"))
		text, _, _ := switchJobState(j, s.Connected)
		if j.Phase == "write-nca" {
			text = "Installing game data…"
		}
		if j.Phase == "commit" || j.Phase == "import-ticket" {
			text = "Finishing installation…"
		}
		if j.Canceling || !s.Connected {
			text, _, _ = switchJobState(j, s.Connected)
		}
		setLabel(phase, text)
		setToolEnabled(cancel, s.Connected && !j.Canceling && j.Phase != "import-ticket" && j.Phase != "commit")
		meter.update(p.ContentDone, p.ContentTotal, "", s.Connected && !j.Canceling)
	})
	return progress, cancel
}
