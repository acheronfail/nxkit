package gui

import (
	"fmt"

	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"
	"github.com/acheronfail/nxkit/lib/switchlink"
)

func confirmLaunchWarning(job switchlink.Job, answer func(bool)) *dialog.ConfirmDialog {
	plan := job.Versions
	remaining := fmt.Sprintf("update v%d", plan.Keep.Version)
	if plan.Keep.Kind == "Base" {
		remaining = fmt.Sprintf("the base game (v%d)", plan.Keep.Version)
	}
	message := fmt.Sprintf("%s may not start with %s. The Switch failed the launch check (%s).\n\nRestore v%d to undo the removal, or finish removal and try the older version. Your saves are kept either way.\n\nNXKit restores the update after two minutes without a choice.",
		job.Name, remaining, job.LaunchWarning, plan.Remove.Version)
	confirm := dialog.NewConfirm("The game may still need an update", message, answer, mainWindow)
	confirm.SetDismissText("Restore update")
	confirm.SetConfirmText("Finish removal")
	confirm.SetConfirmImportance(widget.DangerImportance)
	confirm.Show()
	return confirm
}

// Both warnings arrive on repeated status polls. Keep one dialog per check
// and dismiss it without answering if the console moves on or disconnects.
func (t *switchTools) jobPrompt() func(switchlink.Snapshot) {
	var prompt *dialog.ConfirmDialog
	var session *switchlink.Session
	var jobID uint64
	var warning string
	return func(s switchlink.Snapshot) {
		job := s.Job
		pending := job.PendingFirmware
		if job.Action == "rollback" {
			pending = job.LaunchWarning
		}
		active := t.session != nil && s.Connected && job.Active() && !job.Canceling && pending != ""
		if prompt != nil && (!active || session != t.session || jobID != job.ID || warning != pending) {
			old := prompt
			prompt = nil
			old.Hide()
		}
		if !active || prompt != nil {
			return
		}
		session, jobID, warning = t.session, job.ID, pending
		answer := func(ok bool) {
			if prompt == nil || t.session != session {
				return
			}
			prompt = nil
			if job.Action == "rollback" {
				session.AnswerLaunchWarning(job.ID, job.LaunchWarning, ok)
			} else {
				session.AnswerFirmwareWarning(job.ID, job.PendingFirmware, ok)
			}
			t.update()
		}
		if job.Action == "rollback" {
			prompt = confirmLaunchWarning(job, answer)
		} else {
			prompt = confirmFirmware(job.Name, job.PendingFirmware, s.Device.Firmware, answer)
		}
	}
}
