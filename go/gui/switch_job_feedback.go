package gui

import (
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"
	"github.com/acheronfail/nxkit/lib/switchlink"
)

func (t *switchTools) addJobFeedback(pane *fileToolPane, matches func(string) bool, progress *fyne.Container, updateProgress func(switchlink.Snapshot)) fyne.CanvasObject {
	var shownID uint64
	var dismissed bool
	setActivity := func(job *fileToolJob) {
		if pane.job == nil && job == nil || pane.job != nil && job != nil &&
			pane.job.phase == job.phase && pane.job.inputName == job.inputName && pane.job.progress == job.progress {
			return
		}
		pane.job = job
		if pane.onActivity != nil {
			pane.onActivity()
		}
	}
	refreshLayout := func() {
		if pane.onLayout != nil {
			pane.onLayout()
		}
	}

	var feedback, result *fyne.Container
	result, showResult := newSwitchJobResult(func() {
		dismissed = true
		result.Hide()
		feedback.Hide()
		setActivity(nil)
		refreshLayout()
	})
	progress.Hide()
	feedback = container.NewStack(progress, result)
	feedback.Hide()
	t.render = append(t.render, func(s switchlink.Snapshot) {
		job := s.Job
		if !matches(job.Action) {
			job = switchlink.Job{}
		}
		newJob := shownID != job.ID
		if newJob {
			shownID, dismissed = job.ID, false
		}
		showProgress := job.ID != 0 && job.Active()
		showOutcome := job.ID != 0 && !showProgress && !dismissed
		progressChanged := progress.Visible() != showProgress
		outcomeChanged := result.Visible() != showOutcome
		if showProgress {
			updateProgress(s)
			progress.Show()
		} else if progressChanged {
			updateProgress(switchlink.Snapshot{})
			progress.Hide()
		}
		if showOutcome && (outcomeChanged || newJob) {
			showResult(job)
		} else if !showOutcome && outcomeChanged {
			result.Hide()
		}
		setToolVisible(feedback, showProgress || showOutcome)
		if showProgress || showOutcome {
			message, phase, _ := switchJobState(job, s.Connected)
			setActivity(&fileToolJob{phase: phase, inputName: job.Name, progress: message})
		} else {
			setActivity(nil)
		}
		if newJob || progressChanged || outcomeChanged {
			refreshLayout()
		}
		if (showProgress && newJob || showOutcome && (outcomeChanged || newJob)) && pane.showFeedback != nil {
			pane.showFeedback()
		}
	})
	return feedback
}

func newSwitchJobResult(onDismiss func()) (*fyne.Container, func(switchlink.Job)) {
	panel, show := newToolResultCard(widget.NewButton("Dismiss", onDismiss))
	return panel, func(job switchlink.Job) {
		operation, title := switchJobResultTitles(job.Action)
		switch job.State {
		case "canceled":
			title = operation + " canceled"
		case "partial":
			title = operation + " completed with warning"
			if job.Action == "rollback" {
				title = "Check update removal"
			} else if job.Action == "save-restore" {
				title = "Save restore incomplete"
			}
		case "failed":
			title = operation + " failed"
		}
		message := strings.TrimSpace(job.Message)
		lead := title
		if job.State == "canceled" {
			switch job.Action {
			case "update":
				lead = "File transfer canceled"
			case "save-export", "save-restore":
				if strings.HasPrefix(message, "Save operation canceled") {
					lead = "Save operation canceled"
				}
			}
		}
		if message == lead {
			message = ""
		} else if rest, ok := strings.CutPrefix(message, lead+"."); ok {
			message = strings.TrimSpace(rest)
		}
		_, phase, _ := switchJobState(job, false)
		show(phase, title, job.Name, message)
	}
}

func switchJobResultTitles(action string) (operation, success string) {
	switch action {
	case "install":
		return "Install", "Title installed"
	case "copy-folder":
		return "Folder transfer", "Folder saved to the SD card"
	case "copy", "copy-replace":
		return "File transfer", "File saved to the SD card"
	case "sd-download":
		return "File download", "File saved to the computer"
	case "sd-delete":
		return "File deletion", "File deleted from the SD card"
	case "update":
		return "Companion update", "Companion updated"
	case "save-export":
		return "Save export", "Save export complete"
	case "save-restore":
		return "Save restore", "Save restore complete"
	case "reset-version":
		return "Version reset", "Required version reset"
	case "rollback":
		return "Update removal", "Update removed"
	case "delete":
		return "Title deletion", "Title deleted"
	}
	return "Operation", "Operation complete"
}
