package gui

import (
	"fmt"
	"math"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/acheronfail/nxkit/lib/switchlink"
)

const missingProgress = "—"

// Each meter keeps its space when the total is unknown or the installer changes phase.
type switchProgressMeter struct {
	view       *fyne.Container
	percentage *widget.Label
	amount     *widget.Label
	bar        *widget.ProgressBar
	waiting    *widget.ProgressBarInfinite
}

func newSwitchProgressMeter(title string, details ...fyne.CanvasObject) switchProgressMeter {
	meters := switchProgressMeter{
		percentage: switchProgressValue(), amount: switchProgressValue(),
		bar: widget.NewProgressBar(), waiting: widget.NewProgressBarInfinite(),
	}
	meters.percentage.Alignment = fyne.TextAlignTrailing
	meters.bar.TextFormatter = func() string { return "" }
	meters.waiting.Hide()
	track := container.New(toolProgressLayout{}, meters.bar, meters.waiting)
	heading := container.NewBorder(nil, nil, newSectionHeading(title), nil, meters.percentage)
	rows := append([]fyne.CanvasObject{heading}, details...)
	meters.view = container.NewVBox(append(rows, track, meters.amount)...)
	return meters
}

func (m switchProgressMeter) update(done, total uint64, countSuffix string, waiting bool) {
	percent, amount := missingProgress, missingProgress
	fraction := 0.0
	if total > 0 {
		fraction = float64(min(done, total)) / float64(total)
		percent = fmt.Sprintf("%.0f%%", fraction*100)
		amount = progressBytes(done) + " / " + progressBytes(total) + countSuffix
	}
	setLabel(m.percentage, percent)
	setLabel(m.amount, amount)
	if m.bar.Value != fraction {
		m.bar.SetValue(fraction)
	}
	waiting = waiting && total == 0
	if waiting != m.waiting.Visible() {
		setToolVisible(m.waiting, waiting)
		setToolVisible(m.bar, !waiting)
	}
}

func switchProgressLabel(text string) *widget.Label {
	label := widget.NewLabel(text)
	label.Truncation = fyne.TextTruncateEllipsis
	return label
}

func switchProgressValue() *widget.Label {
	label := widget.NewLabelWithStyle(missingProgress, fyne.TextAlignLeading, fyne.TextStyle{Monospace: true})
	label.Truncation = fyne.TextTruncateEllipsis
	return label
}

func progressDuration(seconds uint64) string {
	return fmt.Sprintf("%02d:%02d:%02d", seconds/3600, seconds/60%60, seconds%60)
}

func progressBytes(bytes uint64) string {
	return formatBytes(int64(min(bytes, math.MaxInt64)))
}

func progressRate(rate uint64, measured bool) string {
	if rate == 0 && !measured {
		return missingProgress
	}
	return progressBytes(rate) + "/s"
}

func switchJobState(job switchlink.Job, connected bool) (string, fileToolPhase, widget.Importance) {
	switch job.State {
	case "queued", "running":
		switch {
		case job.Canceling:
			return "Canceling…", toolCanceling, widget.WarningImportance
		case !connected:
			return "Waiting for the Switch…", toolRunning, widget.WarningImportance
		}
		phase := "Preparing…"
		switch job.Phase {
		case "parse":
			phase = "Reading package metadata"
		case "write-nca":
			phase = "Writing content"
		case "verify-nca":
			phase = "Checking installed content"
		case "firmware":
			phase = "Waiting for firmware confirmation"
		case "content-meta":
			phase = "Processing title metadata"
		case "import-ticket":
			phase = "Importing ticket"
		case "commit":
			phase = "Registering title"
		case "copy-file":
			phase = "Copying file to the SD card"
		case "copy-folder":
			phase = "Copying folder to the SD card"
		case "save-file":
			phase = "Saving file"
		case "save-folder":
			phase = "Saving folder"
		case "update-companion":
			phase = "Replacing the companion NRO"
		case "save-export":
			phase = "Exporting saves"
		case "save-restore":
			phase = "Restoring saves"
		case "launch-warning":
			phase = "Waiting for the Switch…"
			if job.LaunchWarning != "" {
				return "Waiting for your choice…", toolRunning, widget.WarningImportance
			}
		case "reset-version":
			phase = "Resetting required version…"
		case "rollback":
			phase = "Removing update…"
		case "delete":
			phase = "Deleting title…"
		case "sd-delete":
			phase = "Deleting file…"
		case "sd-download":
			phase = "Copying file to the computer"
		}
		return phase, toolRunning, widget.MediumImportance
	case "complete":
		return "Complete", toolComplete, widget.SuccessImportance
	case "canceled":
		return "Canceled", toolCanceled, widget.WarningImportance
	case "partial":
		if job.Action == "save-restore" || job.Action == "rollback" {
			return "Incomplete", toolWarning, widget.WarningImportance
		}
		return "Completed with warning", toolWarning, widget.WarningImportance
	case "failed":
		return "Failed", toolFailed, widget.DangerImportance
	}
	return "", toolComplete, widget.MediumImportance
}

func (t *switchTools) jobFeedback(pane *fileToolPane, fileCopy bool) fyne.CanvasObject {
	cancel := widget.NewButton("Cancel", func() {
		if t.session != nil {
			t.session.Cancel()
			t.update()
		}
	})
	heading := "Install progress"
	meterHeading, etaHeading := "Current file", "File ETA"
	workHeading := "Processing"
	if fileCopy {
		heading = "File transfer"
		meterHeading, etaHeading = "Transfer progress", "ETA"
		workHeading = "SD write"
	}
	phaseLabel := switchProgressLabel("")
	phaseLabel.TextStyle.Bold = true
	phaseLabel.SizeName = theme.SizeNameSubHeadingText
	jobName := newPathLabel(missingProgress)
	currentFile := newPathLabel(missingProgress)
	overall := newSwitchProgressMeter("Package content")
	file := newSwitchProgressMeter(meterHeading, currentFile)

	metrics := container.NewGridWithColumns(2)
	addMetric := func(name string) (*widget.Label, *widget.Label) {
		caption := widget.NewLabel(name)
		value := switchProgressValue()
		value.Alignment = fyne.TextAlignTrailing
		cell := container.NewBorder(nil, nil, caption, nil, value)
		if len(metrics.Objects)%2 == 0 {
			cell = container.New(layout.NewCustomPaddedLayout(0, 0, 0, controlGap), cell)
		}
		metrics.Add(cell)
		return caption, value
	}
	_, elapsed := addMetric("Elapsed")
	_, eta := addMetric(etaHeading)
	_, workRate := addMetric(workHeading)
	_, receiveRate := addMetric("Transfer")
	_, received := addMetric("Received")
	_, source := addMetric("Source size")
	storage, free := addMetric("SD free")
	_, capacity := addMetric("Capacity")

	meters := container.New(layout.NewCustomPaddedVBoxLayout(controlGap))
	if !fileCopy {
		meters.Add(overall.view)
	}
	meters.Add(file.view)
	transferPanel := newSectionPanel(container.New(layout.NewCustomPaddedVBoxLayout(4),
		switchFieldAction(container.NewVBox(newSectionHeading(heading), jobName), container.NewCenter(cancel)),
		phaseLabel, meters, widget.NewSeparator(), metrics,
	))
	panel := transferPanel
	var sdPanel *fyne.Container
	var renderSD func(switchlink.Snapshot)
	if fileCopy {
		sdPanel, renderSD = t.sdFileProgress()
		panel = container.NewStack(transferPanel, sdPanel)
	}
	matches := func(action string) bool {
		if fileCopy {
			return action == "copy" || action == "copy-replace" || action == "copy-folder" || action == "update" ||
				action == "sd-download" || action == "sd-delete"
		}
		return action == "install"
	}
	return t.addJobFeedback(pane, matches, panel, func(s switchlink.Snapshot) {
		job := s.Job
		if fileCopy {
			sdAction := job.Action == "sd-download" || job.Action == "sd-delete"
			layoutChanged := sdPanel.Visible() != sdAction
			setToolVisible(sdPanel, sdAction)
			setToolVisible(transferPanel, !sdAction)
			if sdAction {
				renderSD(s)
			}
			if layoutChanged && pane.onLayout != nil {
				pane.onLayout()
			}
			if sdAction {
				return
			}
		}
		if job.ID == 0 {
			overall.update(0, 0, "", false)
			file.update(0, 0, "", false)
			return
		}

		finishing := job.Phase == "import-ticket" || job.Phase == "commit" ||
			job.Phase == "save-file" || job.Phase == "save-folder" || job.Phase == "update-companion"
		setToolEnabled(cancel, s.Connected && !job.Canceling && !finishing)
		message, _, importance := switchJobState(job, s.Connected)
		setLabel(jobName, job.Name)
		if phaseLabel.Importance != importance || phaseLabel.Text != message {
			phaseLabel.Importance = importance
			phaseLabel.SetText(message)
		}
		progress := job.Progress
		name := progress.Item
		if fileCopy && name == "" {
			name = job.Name
		}
		if name == "" {
			name = missingProgress
		}
		setLabel(currentFile, name)
		counts := ""
		if progress.FilesTotal > 0 {
			counts = fmt.Sprintf(" · %d / %d files", progress.FilesDone, progress.FilesTotal)
		}
		waiting := s.Connected && !job.Canceling
		if !fileCopy {
			overall.update(progress.ContentDone, progress.ContentTotal, counts, waiting && job.Total == 0)
		}
		written, total := job.Written, job.Total
		file.update(written, total, "", fileCopy && waiting && !finishing)

		timeText, etaText := missingProgress, missingProgress
		workText, receiveRateText := missingProgress, missingProgress
		receivedText, sourceText := missingProgress, missingProgress
		freeText, capacityText := missingProgress, missingProgress
		if progress.Reported {
			timeText = progressDuration(progress.Elapsed)
			receivedText = progressBytes(progress.Received)
			if progress.Capacity > 0 {
				freeText, capacityText = progressBytes(progress.FreeSpace), progressBytes(progress.Capacity)
			}
		}
		if waiting && !finishing {
			measured := fileCopy && progress.Reported && progress.Elapsed > 0
			receiveRateText = progressRate(progress.ReceiveRate, measured)
			if total > written {
				workText = progressRate(progress.Rate, measured)
				if progress.Rate > 0 {
					etaText = progressDuration(1 + (total-written-1)/progress.Rate)
				}
			}
		}
		if job.SourceSize > 0 || (fileCopy && progress.Reported) {
			sourceText = progressBytes(job.SourceSize)
		}
		freeLabel := "SD free"
		if !fileCopy && job.Target == "nand" {
			freeLabel = "NAND free"
		}
		setLabel(storage, freeLabel)
		setLabel(elapsed, timeText)
		setLabel(eta, etaText)
		setLabel(workRate, workText)
		setLabel(receiveRate, receiveRateText)
		setLabel(received, receivedText)
		setLabel(source, sourceText)
		setLabel(free, freeText)
		setLabel(capacity, capacityText)
	})
}

func (t *switchTools) sdFileProgress() (*fyne.Container, func(switchlink.Snapshot)) {
	heading, name := toolHeading(""), newPathLabel("")
	meter := newSwitchProgressMeter("Transfer progress")
	cancel := widget.NewButton("Cancel", func() {
		if t.session != nil {
			t.session.Cancel()
			t.update()
		}
	})
	panel := switchControlPanel(switchFieldAction(container.NewVBox(heading, name), cancel), meter.view)
	return panel, func(s switchlink.Snapshot) {
		job := s.Job
		label, _, importance := switchJobState(job, s.Connected)
		if job.Action == "sd-delete" && job.Phase == "" && s.Connected {
			label = "Deleting file…"
		}
		if heading.Importance != importance {
			heading.Importance = importance
			heading.Refresh()
		}
		setLabel(heading, label)
		setLabel(name, job.Name)
		download := job.Action == "sd-download"
		setToolVisible(cancel, download)
		setToolVisible(meter.view, download)
		setToolEnabled(cancel, s.Connected && !job.Canceling)
		if download {
			meter.update(job.Written, job.Total, "", s.Connected && !job.Canceling)
		}
		panel.Refresh()
	}
}
