package gui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/acheronfail/nxkit/lib/keys"
)

type fileToolResult struct {
	path    string
	message string
	warning bool
}

type fileToolPhase uint8

const (
	toolRunning fileToolPhase = iota
	toolCanceling
	toolComplete
	toolCanceled
	toolFailed
	toolWarning
)

type fileToolJob struct {
	phase     fileToolPhase
	inputName string
	progress  string
	inPlace   bool
	cancel    context.CancelFunc
}

func (job *fileToolJob) running() bool {
	return job != nil && (job.phase == toolRunning || job.phase == toolCanceling)
}

func (job *fileToolJob) activityStatus() string {
	switch job.phase {
	case toolRunning:
		return job.progress
	case toolCanceling:
		return "Canceling…"
	case toolComplete:
		return "Complete"
	case toolCanceled:
		return "Canceled"
	case toolFailed:
		return "Failed"
	case toolWarning:
		return job.progress
	}
	return ""
}

type toolProgressLayout struct{}

func (toolProgressLayout) MinSize([]fyne.CanvasObject) fyne.Size {
	return fyne.NewSize(0, 8)
}

func (toolProgressLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	for _, object := range objects {
		object.Resize(size)
	}
}

type fileToolPane struct {
	viewport *container.Scroll
	action   fyne.CanvasObject
	*toolDropTarget
	title        string
	description  string
	job          *fileToolJob
	refresh      func()
	onLayout     func()
	onActivity   func()
	showFeedback func()
	activate     func()
}

type fileToolSource struct {
	label       string
	dropHint    string
	filters     []nativeFileFilter
	splitFolder bool
	route       func(*fileToolPane, string)
}

func newFileTool(tool fileTool, source fileToolSource, deps toolsTabDependencies) *fileToolPane {
	pane := &fileToolPane{title: tool.title}
	var inputPath, outputPath, outputDirectory string
	var inputName string

	input := newPathLabel("")
	output := newPathLabel("")
	folder := newPathLabel("")
	folderLabel := widget.NewLabel("Save in")
	status := toolHeading("")
	message := toolText("")
	message.Hide()
	setMessage := func(text string) {
		message.SetText(text)
		setToolVisible(message, text != "")
	}
	publishActivity := func() {
		if pane.onActivity != nil {
			pane.onActivity()
		}
	}

	progress := widget.NewProgressBar()
	progress.TextFormatter = func() string { return "" }
	progress.Hide()
	busy := widget.NewProgressBarInfinite()
	busy.Hide()
	progressArea := container.New(toolProgressLayout{}, progress, busy)
	progressArea.Hide()
	feedback := container.New(layout.NewCustomPaddedVBoxLayout(4), status, progressArea)

	keepLabel := "Keep original file"
	if tool.mergeFolder {
		keepLabel = "Keep original parts"
	}
	archive := widget.NewCheck("Save parts in a Switch archive folder", nil)
	format := widget.NewAccordion(widget.NewAccordionItem("Split format", archive))
	format.Hidden = !tool.archive
	keep := widget.NewCheck(keepLabel, nil)
	keep.SetChecked(true)
	keep.Hidden = tool.inPlace == ""
	originals := toolText(tool.inPlace)
	controls := container.NewVBox(keep, format)
	keyMessage := toolText("Compression requires prod.keys.")

	run := widget.NewButton(tool.runText, nil)
	run.Importance = widget.HighImportance
	reveal := widget.NewButtonWithIcon("Show output", theme.FolderOpenIcon(), nil)
	reveal.Importance = widget.HighImportance
	dismiss := widget.NewButton("Dismiss", nil)
	resultActions := container.NewHBox(reveal)
	resultCard, showResult := newToolResultCard(dismiss, resultActions)
	stop := widget.NewButton("Cancel", nil)
	clear := widget.NewButton("Clear", nil)
	clear.Importance = widget.LowImportance

	var changeDestination *widget.Button
	var folderField fyne.CanvasObject = folder
	if tool.customDestination && deps.chooseFolder != nil {
		changeDestination = widget.NewButton("Change output folder…", nil)
		changeDestination.Importance = widget.LowImportance
		folderField = container.NewBorder(nil, nil, nil, changeDestination, folder)
	}
	details := container.NewVBox(container.New(layout.NewFormLayout(),
		widget.NewLabel("Input"), input,
		widget.NewLabel(tool.outputLabel), output,
		folderLabel, folderField,
	))
	if tool.outputNote != "" {
		details.Add(toolText(tool.outputNote))
	}
	options := container.NewVBox(widget.NewSeparator(), controls, originals)
	actions := container.New(layout.NewCustomPaddedHBoxLayout(controlGap), run, stop, clear)
	dropHint := toolHeading(source.dropHint)
	chooseText := "Choose " + source.label + "…"
	changeText := "Choose another " + source.label + "…"

	var choose, chooseFolder *widget.Button
	var picker *fyne.Container
	var body *fyne.Container
	var formOrder, feedbackOrder []fyne.CanvasObject
	var keysHelp fyne.CanvasObject = keyMessage
	if tool.needsKeys && deps.openSettings != nil {
		openSettings := widget.NewButton("Open Settings", deps.openSettings)
		openSettings.Importance = widget.HighImportance
		keysHelp = container.NewBorder(nil, nil, nil, openSettings, keyMessage)
	}
	currentlyHasKeys := func() bool { return state != nil && state.Keys != nil }
	hasOutput := func() bool {
		return pane.job != nil && (pane.job.phase == toolComplete || pane.job.phase == toolWarning)
	}
	needsNewInput := func() bool {
		job := pane.job
		return job != nil && job.inPlace && (job.phase == toolFailed || job.phase == toolCanceled)
	}
	pane.refresh = func() {
		job := pane.job
		running := job.running()
		completed := hasOutput()
		hasSelection := inputPath != ""
		missingKeys := hasSelection && tool.needsKeys && !currentlyHasKeys()
		canRetry := !completed && !needsNewInput()
		formEditable := !running && canRetry
		showOriginals := canRetry && tool.inPlace != "" && !keep.Checked
		showControls := formEditable && (tool.archive || tool.inPlace != "")
		setToolVisible(originals, showOriginals)
		setToolVisible(controls, showControls)
		setToolVisible(options, hasSelection && (showControls || showOriginals))
		setToolVisible(keysHelp, missingKeys && !running && !completed)
		canChoose := !running || source.route != nil
		setToolVisible(picker, canChoose)
		setToolVisible(dropHint, !hasSelection)
		setToolVisible(details, hasSelection)
		setToolVisible(actions, hasSelection && canRetry)
		setToolVisible(feedback, running)
		setToolVisible(run, formEditable)
		setToolVisible(clear, formEditable)
		setToolVisible(stop, running)
		setToolVisible(reveal, completed)
		setToolVisible(resultActions, completed)
		folderText := "Save in"
		if completed {
			folderText = "Saved in"
		}
		folderLabel.SetText(folderText)
		buttonText := chooseText
		chooseImportance := widget.HighImportance
		if hasSelection {
			buttonText = changeText
			chooseImportance = widget.MediumImportance
		}
		choose.SetText(buttonText)
		if choose.Importance != chooseImportance {
			choose.Importance = chooseImportance
			choose.Refresh()
		}
		setToolEnabled(choose, canChoose)
		if chooseFolder != nil {
			setToolEnabled(chooseFolder, canChoose)
		}
		if changeDestination != nil {
			setToolVisible(changeDestination, hasSelection && formEditable)
		}
		setToolEnabled(archive, formEditable)
		setToolEnabled(keep, formEditable)
		setToolEnabled(run, formEditable && hasSelection && outputPath != "" && !missingKeys)
		setToolEnabled(stop, running && job.phase != toolCanceling)
		importance := widget.HighImportance
		if !keep.Checked {
			importance = widget.DangerImportance
		}
		if run.Importance != importance {
			run.Importance = importance
			run.Refresh()
		}
		body.Objects = formOrder
		if running || completed {
			body.Objects = feedbackOrder
		}
		publishActivity()
		if pane.onLayout != nil {
			pane.onLayout()
		}
	}

	reset := func() {
		inputPath, outputPath, outputDirectory, inputName = "", "", "", ""
		pane.job = nil
		resultCard.Hide()
		setMessage("")
		keep.SetChecked(true)
		archive.SetChecked(false)
	}
	showOutput := func() {
		output.SetText(filepath.Base(outputPath))
		folder.SetText(filepath.Dir(outputPath))
	}
	updateOutput := func() {
		if inputPath == "" {
			return
		}
		outputPath, _ = tool.outputPath(inputPath, archive.Checked)
		if outputDirectory != "" {
			outputPath = filepath.Join(outputDirectory, filepath.Base(outputPath))
		}
		showOutput()
		setMessage(toolOutputIssue(outputPath, archive.Checked))
		pane.refresh()
	}
	pick := func(selected string) {
		if pane.job.running() {
			setMessage("Wait for this job to finish before choosing another file.")
			pane.refresh()
			return
		}
		valid, err := toolInputPath(selected, tool.mergeFolder || tool.splitInput)
		if err == nil {
			_, err = tool.outputPath(valid, false)
		}
		if err != nil {
			if pane.job == nil {
				reset()
			}
			setMessage("Choose a different input. " + err.Error())
			pane.refresh()
			return
		}
		reset()
		inputPath, inputName = valid, filepath.Base(selected)
		if (tool.mergeFolder || tool.splitInput) && inputName == "00" && selected == valid {
			inputName = "00 in " + filepath.Base(filepath.Dir(selected))
		}
		input.SetText(inputName)
		updateOutput()
	}

	chooseInput := pick
	if source.route != nil {
		chooseInput = func(path string) { source.route(pane, path) }
	}
	choose = widget.NewButtonWithIcon(chooseText, theme.FileIcon(), func() { deps.chooseFile(chooseText, source.filters, chooseInput) })
	picker = container.New(layout.NewCustomPaddedHBoxLayout(controlGap), choose)
	if source.splitFolder && deps.chooseFolder != nil {
		chooseFolder = widget.NewButtonWithIcon("Choose split folder…", theme.FolderOpenIcon(), func() {
			deps.chooseFolder("Choose a folder containing 00", chooseInput)
		})
		picker.Add(chooseFolder)
	}
	if changeDestination != nil {
		changeDestination.OnTapped = func() {
			selected := inputPath
			deps.chooseFolder("Choose an output folder", func(directory string) {
				if directory != "" && inputPath == selected && !pane.job.running() && !hasOutput() && !needsNewInput() {
					outputDirectory = directory
					updateOutput()
				}
			})
		}
	}
	archive.OnChanged = func(bool) {
		if inputPath != "" && !pane.job.running() && !hasOutput() && !needsNewInput() {
			updateOutput()
		}
	}
	keep.OnChanged = func(bool) { pane.refresh() }
	clear.OnTapped = func() {
		reset()
		pane.refresh()
		restoreToolFocus(clear, choose)
	}
	dismiss.OnTapped = func() {
		if hasOutput() || needsNewInput() {
			reset()
		} else {
			pane.job = nil
			resultCard.Hide()
		}
		pane.refresh()
		next := choose
		if run.Visible() && !run.Disabled() {
			next = run
		}
		restoreToolFocus(dismiss, next)
	}
	stop.OnTapped = func() {
		job := pane.job
		if job == nil || job.phase != toolRunning {
			return
		}
		job.phase = toolCanceling
		status.Importance = widget.WarningImportance
		status.SetText("Canceling…")
		job.cancel()
		pane.refresh()
	}
	reveal.OnTapped = func() {
		if err := deps.reveal(outputPath); err != nil {
			setMessage("Couldn’t show the output. " + err.Error())
			pane.refresh()
		}
	}

	run.OnTapped = func() {
		if pane.job.running() || inputPath == "" || outputPath == "" || hasOutput() || needsNewInput() {
			return
		}
		var keyset *keys.Keys
		if tool.needsKeys {
			if !currentlyHasKeys() {
				pane.refresh()
				return
			}
			keyset = state.Keys
		}

		asArchive, inPlace := archive.Checked, !keep.Checked
		selectedInput, expectedOutput := inputPath, outputPath
		if issue := toolOutputIssue(expectedOutput, asArchive); issue != "" {
			setMessage(issue)
			pane.refresh()
			return
		}
		start := func() {
			if pane.job.running() || hasOutput() || needsNewInput() || inputPath != selectedInput || outputPath != expectedOutput ||
				archive.Checked != asArchive || !keep.Checked != inPlace {
				return
			}
			ctx, cancel := context.WithCancel(context.Background())
			job := &fileToolJob{phase: toolRunning, inputName: inputName, progress: "Starting…", inPlace: inPlace, cancel: cancel}
			pane.job = job
			resultCard.Hide()
			setMessage("")
			status.Importance = widget.MediumImportance
			status.SetText(tool.runningText + "…")
			progressArea.Show()
			busy.Show()
			pane.refresh()
			if pane.showFeedback != nil {
				pane.showFeedback()
			}
			restoreToolFocus(run, stop)

			runTask(func() {
				defer cancel()
				var lastUpdate time.Time
				result, err := tool.run(ctx, selectedInput, expectedOutput, asArchive, inPlace, keyset, func(done, total int64) {
					if done != 0 && done < total && time.Since(lastUpdate) < 80*time.Millisecond {
						return
					}
					lastUpdate = time.Now()
					deps.updateUI(func() {
						if pane.job != job || job.phase != toolRunning {
							return
						}
						if total <= 0 || done >= total {
							job.progress = "Finalizing…"
							status.SetText("Finalizing output…")
							progress.Hide()
							busy.Show()
						} else {
							busy.Hide()
							fraction := float64(done) / float64(total)
							job.progress = fmt.Sprintf("%d%%", int(fraction*100))
							progress.SetValue(fraction)
							progress.Show()
							status.SetText(fmt.Sprintf("%s · %s · %s of %s", tool.runningText, job.progress, formatBytes(done), formatBytes(total)))
						}
						publishActivity()
					})
				})
				deps.updateUI(func() {
					if pane.job != job {
						return
					}
					busy.Hide()
					progress.Hide()
					progressArea.Hide()
					setMessage("")
					var heading, detail string
					switch {
					case err == nil:
						job.phase = toolComplete
						outputPath = result.path
						showOutput()
						heading, detail = tool.successText, result.message
						if result.warning {
							job.phase = toolWarning
							job.progress = "Completed with warning"
							heading += " with warning"
						}
					case errors.Is(err, context.Canceled):
						job.phase = toolCanceled
						heading = "Canceled"
					default:
						job.phase = toolFailed
						heading, detail = tool.failureText, err.Error()
					}
					if needsNewInput() {
						warning := "Check your files before continuing. The original may have changed and the output may be incomplete."
						if detail != "" {
							warning += "\n" + detail
						}
						detail = warning
					}
					showResult(job.phase, heading, job.inputName, detail)
					pane.refresh()
					if pane.showFeedback != nil {
						pane.showFeedback()
					}
					next := run
					if hasOutput() {
						next = reveal
					} else if needsNewInput() {
						next = choose
					}
					restoreToolFocus(stop, next)
				})
			})
		}
		if inPlace {
			confirm := dialog.NewConfirm(tool.runText+" in place?", tool.inPlace+" Canceling can leave the original changed.", func(ok bool) {
				if ok {
					start()
				}
			}, mainWindow)
			confirm.SetDismissText("Cancel")
			confirm.SetConfirmText(tool.runText + " in place")
			confirm.SetConfirmImportance(widget.DangerImportance)
			confirm.Show()
			return
		}
		start()
	}

	inputContent := container.New(layout.NewCustomPaddedVBoxLayout(controlGap), dropHint, details, picker, keysHelp)
	inputPanel := newSectionPanel(inputContent)
	formOrder = []fyne.CanvasObject{resultCard, inputPanel, options, message, actions}
	feedbackOrder = []fyne.CanvasObject{resultCard, feedback, message, actions, inputPanel, options}
	body = container.New(layout.NewCustomPaddedVBoxLayout(panelGap), formOrder...)
	pane.toolDropTarget = newToolDropTarget(body, pick)
	pane.onInvalid = func(text string) {
		setMessage(text)
		pane.refresh()
	}
	pane.refresh()
	return pane
}

func toolInputPath(path string, allowFolder bool) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if allowFolder && info.IsDir() {
		part := filepath.Join(path, "00")
		if info, err := os.Stat(part); err == nil && info.Mode().IsRegular() {
			return part, nil
		}
		return "", fmt.Errorf("pick a folder containing a part named 00")
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("choose a regular file")
	}
	return path, nil
}

func toolOutputIssue(path string, archive bool) string {
	if archive {
		path = filepath.Dir(path)
	}
	if _, err := os.Lstat(path); err == nil {
		return fmt.Sprintf("%s already exists. Move or rename it, then try again.", filepath.Base(path))
	} else if !errors.Is(err, os.ErrNotExist) {
		return err.Error()
	}
	return ""
}

func toolText(text string) *widget.Label {
	label := widget.NewLabel(text)
	label.Wrapping = fyne.TextWrapWord
	return label
}

func toolHeading(text string) *widget.Label {
	label := toolText(text)
	label.TextStyle.Bold = true
	return label
}

func setToolVisible(object fyne.CanvasObject, visible bool) {
	if visible {
		object.Show()
	} else {
		object.Hide()
	}
}

func setToolEnabled(widget fyne.Disableable, enabled bool) {
	if enabled {
		widget.Enable()
	} else {
		widget.Disable()
	}
}

func restoreToolFocus(from, to *widget.Button) {
	if app := fyne.CurrentApp(); app != nil {
		if c := app.Driver().CanvasForObject(from); c != nil && c.Focused() == from {
			c.Focus(to)
		}
	}
}
