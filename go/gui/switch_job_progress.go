package gui

import (
	"fmt"
	"math"
	"strings"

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
		}
		return phase, toolRunning, widget.MediumImportance
	case "complete":
		return "Complete", toolComplete, widget.SuccessImportance
	case "canceled":
		return "Canceled", toolCanceled, widget.MediumImportance
	case "partial":
		return "Completed with a warning", toolFailed, widget.WarningImportance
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
	result := toolText("")
	result.Hide()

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
	panel := newSectionPanel(container.New(layout.NewCustomPaddedVBoxLayout(4),
		switchFieldAction(container.NewVBox(newSectionHeading(heading), jobName), container.NewCenter(cancel)),
		phaseLabel, meters, widget.NewSeparator(), metrics, result,
	))
	panel.Hide()
	var shownJob uint64

	t.render = append(t.render, func(s switchlink.Snapshot) {
		job := s.Job
		isFolder := job.Action == "copy-folder"
		isCopy := isFolder || job.Action == "copy" || job.Action == "copy-replace" || job.Action == "update"
		visible := job.ID != 0 && (fileCopy && isCopy || !fileCopy && job.Action == "install")
		wasVisible := panel.Visible()
		if !visible {
			if wasVisible {
				shownJob = 0
				overall.update(0, 0, "", false)
				file.update(0, 0, "", false)
				panel.Hide()
				pane.job = nil
				if pane.onActivity != nil {
					pane.onActivity()
				}
			}
			return
		}

		active := job.Active()
		finishing := job.Phase == "import-ticket" || job.Phase == "commit" ||
			job.Phase == "save-file" || job.Phase == "save-folder" || job.Phase == "update-companion"
		setToolEnabled(cancel, s.Connected && active && !job.Canceling && !finishing)
		message, phase, importance := switchJobState(job, s.Connected)
		setLabel(jobName, job.Name)
		if phaseLabel.Importance != importance || phaseLabel.Text != message {
			phaseLabel.Importance = importance
			phaseLabel.SetText(message)
		}
		next := fileToolJob{phase: phase, inputName: job.Name, progress: message}
		if pane.job == nil || pane.job.phase != phase || pane.job.inputName != job.Name || pane.job.progress != message {
			pane.job = &next
			if pane.onActivity != nil {
				pane.onActivity()
			}
		}

		progress := job.Progress
		name := progress.Item
		if isCopy && name == "" {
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
		waiting := active && s.Connected && !job.Canceling
		if !fileCopy {
			overall.update(progress.ContentDone, progress.ContentTotal, counts, waiting && job.Total == 0)
		}
		written, total := job.Written, job.Total
		if isCopy && (job.State == "complete" || job.State == "partial") {
			written, total = job.SourceSize, job.SourceSize
		}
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
			measured := isCopy && progress.Reported && progress.Elapsed > 0
			receiveRateText = progressRate(progress.ReceiveRate, measured)
			if total > written {
				workText = progressRate(progress.Rate, measured)
				if progress.Rate > 0 {
					etaText = progressDuration(1 + (total-written-1)/progress.Rate)
				}
			}
		}
		if job.SourceSize > 0 || (isCopy && progress.Reported) {
			sourceText = progressBytes(job.SourceSize)
		}
		freeLabel := "SD free"
		if !isCopy && job.Target == "nand" {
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

		detail := ""
		if !active {
			detail = job.Message
			if !isCopy && job.Diagnostic != "" {
				counts, _, _ := strings.Cut(job.Diagnostic, " | ")
				detail = strings.TrimSpace(detail + "\n" + counts)
			}
		}
		layoutChanged := !wasVisible || result.Text != detail
		setLabel(result, detail)
		if result.Visible() != (detail != "") {
			setToolVisible(result, detail != "")
		}
		if !wasVisible {
			panel.Show()
		}
		if layoutChanged && pane.onLayout != nil {
			pane.onLayout()
		}
		if shownJob != job.ID {
			shownJob = job.ID
			if pane.showFeedback != nil {
				pane.showFeedback()
			}
		}
	})
	return panel
}
