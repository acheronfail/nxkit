package gui

import (
	"cmp"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/acheronfail/nxkit/lib/switchlink"
)

type saveChoice struct{ id, name string }

func setSaveChoices(selectBox *widget.Select, choices []saveChoice, selected string) {
	options := make([]string, len(choices))
	index := 0
	for i, choice := range choices {
		options[i] = choice.name
		if choice.id == selected {
			index = i
		}
	}
	if !slices.Equal(selectBox.Options, options) || selectBox.SelectedIndex() != index {
		onChanged := selectBox.OnChanged
		selectBox.OnChanged = nil
		selectBox.SetOptions(options)
		selectBox.SetSelectedIndex(index)
		selectBox.OnChanged = onChanged
	}
}

func saveChoices(choices []saveChoice) []saveChoice {
	counts := make(map[string]int)
	for _, choice := range choices {
		counts[choice.name]++
	}
	for i, choice := range choices {
		if counts[choice.name] > 1 {
			choices[i].name += " · " + choice.id
		}
	}
	return choices
}

func saveProfileChoices(s switchlink.SaveInventory) (export, restore []saveChoice) {
	export = []saveChoice{{switchlink.AllSaves, "All users and shared saves"}}
	restore = []saveChoice{{switchlink.AllSaves, "Original users"}}
	seen := make(map[string]bool)
	for _, profile := range s.Profiles {
		name := cmp.Or(profile.Name, "User · "+profile.ID[:8])
		export = append(export, saveChoice{profile.ID, name})
		restore = append(restore, saveChoice{profile.ID, name})
		seen[profile.ID] = true
	}
	for _, entry := range s.Entries {
		id := entry.ProfileID
		if seen[id] {
			continue
		}
		seen[id] = true
		name := "User · " + id[:8]
		if id == switchlink.SharedSaveProfile {
			name = "Shared device saves"
		}
		export = append(export, saveChoice{id, name})
	}
	return saveChoices(export), saveChoices(restore)
}

func (t *switchTools) savesPane(deps toolsTabDependencies) *fileToolPane {
	pane := &fileToolPane{title: "Save backups", description: "Export game saves to this computer or restore an NXKit backup to your Switch."}
	const all = switchlink.AllSaves
	var activeSession *switchlink.Session
	var archive switchlink.SaveBackup
	var entries []switchlink.SaveEntry
	var checking bool
	var exportChoices, restoreChoices []saveChoice
	var inventoryRevision, catalogRevision uint64
	var inventoryPending bool
	var entriesCount, titleCount, userCount int
	var titles, titleChoices []saveTitle
	var updateTitleBrowser func(switchlink.Snapshot, []saveTitle, bool)
	var previewTitle, previewProfile string
	var matches int
	exportTitle, exportProfile, target := all, all, all
	titleName := newPathLabel("All titles")
	fileName := newPathLabel("No backup selected")
	fileSummary := toolText("")
	matchCount := toolText("")
	preview := container.New(layout.NewCustomPaddedVBoxLayout(switchControlRowGap))
	selection := container.NewVBox(matchCount, preview)
	availability, setAvailability := newActivityStatus(toolText(""))
	exportFeedback, setExportFeedback := newSwitchFeedback(pane)
	restoreFeedback, setRestoreFeedback := newSwitchFeedback(pane)
	profile := widget.NewSelect(nil, nil)
	profile.OnChanged = func(string) {
		if i := profile.SelectedIndex(); i >= 0 {
			exportProfile = exportChoices[i].id
			setExportFeedback("")
			t.update()
		}
	}
	chooseTitle := widget.NewButtonWithIcon("Choose title…", theme.SearchIcon(), func() {
		session, selectedProfile := t.session, exportProfile
		updateTitleBrowser = t.chooseSaveTitle(titleChoices, func(id string) {
			if t.session != session || exportProfile != selectedProfile {
				return
			}
			exportTitle = id
			setExportFeedback("")
			t.update()
		}, func() { updateTitleBrowser = nil })
	})
	refresh := widget.NewButtonWithIcon("Refresh saves", theme.ViewRefreshIcon(), func() {
		if t.session != nil {
			t.session.RefreshSaves()
			setExportFeedback("")
			t.update()
		}
	})
	filters := []nativeFileFilter{extensionFilter("NXKit save backups", switchlink.SaveBackupExtension)}
	export := widget.NewButton("Export all…", func() {
		session, title, user := t.session, exportTitle, exportProfile
		name := "Switch saves " + time.Now().Format("2006-01-02 150405") + switchlink.SaveBackupExtension
		deps.saveFile("Export Switch saves", name, filters, func(path string) {
			if session == nil || t.session != session {
				return
			}
			if err := session.ExportSaves(path, title, user); err != nil {
				setExportFeedback(err.Error())
				return
			}
			setExportFeedback("")
			t.update()
		})
	})
	export.Importance = widget.HighImportance

	pick := func(path string) {
		session := t.session
		if session == nil || !t.snapshot.Connected || !t.snapshot.Device.SaveBackups || t.snapshot.Job.Active() || checking {
			return
		}
		archive, entries = switchlink.SaveBackup{}, nil
		entriesCount, titleCount, userCount = 0, 0, 0
		target = all
		checking = true
		setLabel(fileName, filepath.Base(path))
		setRestoreFeedback("")
		t.update()
		go func() {
			backup, err := switchlink.ReadSaveBackup(path)
			deps.updateUI(func() {
				if t.session != session {
					return
				}
				checking = false
				if err != nil {
					setRestoreFeedback(err.Error())
				} else {
					archive, entries = backup, backup.Entries()
					titles, users := make(map[string]bool), make(map[string]bool)
					for _, entry := range entries {
						titles[entry.TitleID] = true
						if entry.ProfileID != switchlink.SharedSaveProfile {
							users[entry.ProfileID] = true
						}
					}
					entriesCount, titleCount, userCount = len(entries), len(titles), len(users)
				}
				t.update()
			})
		}()
	}
	chooseBackup := widget.NewButtonWithIcon("Choose backup…", theme.FileIcon(), func() {
		session := t.session
		deps.chooseFile("Choose an NXKit save backup", filters, func(path string) {
			if t.session == session {
				pick(path)
			}
		})
	})
	profileTarget := widget.NewSelect(nil, nil)
	profileTarget.OnChanged = func(string) {
		if i := profileTarget.SelectedIndex(); i >= 0 {
			target = restoreChoices[i].id
			setRestoreFeedback("")
			t.update()
		}
	}
	targetRow := switchFieldAction(widget.NewLabel("Restore to"), profileTarget)
	restore := widget.NewButton("Restore saves…", func() {
		session, backup, user := t.session, archive, target
		if session == nil || len(entries) == 0 {
			return
		}
		profiles := make(map[string]bool)
		for _, entry := range entries {
			id := entry.ProfileID
			if user != all && id != switchlink.SharedSaveProfile {
				id = user
			}
			profiles[id] = true
		}
		var destinations []string
		for _, choice := range restoreChoices {
			if profiles[choice.id] {
				destinations = append(destinations, choice.name)
			}
		}
		if profiles[switchlink.SharedSaveProfile] {
			destinations = append(destinations, "shared device storage")
		}
		message := fmt.Sprintf("Restore %s from %s to %s? This replaces the current saves for the selected titles and destinations.",
			saveCount(len(entries)), fileName.Text, strings.Join(destinations, ", "))
		confirm := dialog.NewConfirm("Restore Switch saves?", message, func(ok bool) {
			if !ok || t.session != session {
				return
			}
			if err := session.RestoreSaves(backup, user); err != nil {
				setRestoreFeedback(err.Error())
				return
			}
			setRestoreFeedback("")
			t.update()
		}, mainWindow)
		confirm.SetConfirmText("Restore saves")
		confirm.Show()
	})
	restore.Importance = widget.HighImportance

	exportPanel := switchControlPanel(switchFieldAction(newSectionHeading("Export saves"), refresh), availability,
		switchFieldAction(widget.NewLabel("Users"), profile), switchPickerRow(chooseTitle, titleName), selection,
		exportFeedback, widget.NewSeparator(), switchWorkflowFooter(export))
	restorePanel := switchControlPanel(newSectionHeading("Restore saves"), switchPickerRow(chooseBackup, fileName),
		fileSummary, targetRow, restoreFeedback, widget.NewSeparator(), switchWorkflowFooter(restore))
	body := container.New(layout.NewCustomPaddedVBoxLayout(panelGap), t.connection(deps, pane), t.saveJobFeedback(pane), exportPanel, restorePanel)
	pane.toolDropTarget = newToolDropTarget(body, pick)
	pane.onInvalid = setRestoreFeedback
	pane.refresh = t.update

	render := func(s switchlink.Snapshot) {
		if activeSession != t.session {
			activeSession = t.session
			archive, entries, checking = switchlink.SaveBackup{}, nil, false
			exportTitle, exportProfile, target = all, all, all
			entriesCount, titleCount, userCount = 0, 0, 0
			exportChoices = nil
			setLabel(fileName, "No backup selected")
			setExportFeedback("")
			setRestoreFeedback("")
		}
		dataChanged := inventoryRevision != s.Saves.Revision || catalogRevision != s.CatalogRevision ||
			inventoryPending != s.Saves.Pending || len(exportChoices) == 0
		if dataChanged {
			inventoryRevision, catalogRevision, inventoryPending = s.Saves.Revision, s.CatalogRevision, s.Saves.Pending
			exportChoices, restoreChoices = saveProfileChoices(s.Saves)
			if !slices.ContainsFunc(exportChoices, func(choice saveChoice) bool { return choice.id == exportProfile }) {
				exportProfile = all
			}
			setSaveChoices(profile, exportChoices, exportProfile)
			titles = saveTitles(s, exportChoices)
		}
		choicesChanged := dataChanged || previewProfile != exportProfile
		if choicesChanged {
			titleChoices = filterSaveTitles(titles, all, exportProfile)
		}
		if updateTitleBrowser != nil {
			updateTitleBrowser(s, titleChoices, choicesChanged)
		}
		previewChanged := choicesChanged || previewTitle != exportTitle
		if previewChanged {
			previewTitle, previewProfile = exportTitle, exportProfile
			name := exportTitle
			if exportTitle == all {
				name = "All titles"
			} else if i := slices.IndexFunc(titles, func(title saveTitle) bool { return title.id == exportTitle }); i >= 0 {
				name = titles[i].name
			}
			setLabel(titleName, name)
			matches = updateSavePreview(matchCount, preview, filterSaveTitles(titleChoices, exportTitle, all))
		}
		available := s.Connected && s.Device.SaveBackups
		ready := available && !s.Job.Active() && !s.Saves.Pending && s.Saves.Revision > 0 && s.Saves.Error == ""
		message := ""
		switch {
		case !s.Connected:
			message = "Connect a Switch to export or restore saves."
		case !s.Device.SaveBackups:
			message = "Use NXKit Companion 1.14 or newer to work with save backups."
		case s.Saves.Pending:
			message = "Reading saves and users from the Switch…"
		case s.Saves.Error != "":
			message = s.Saves.Error
		}
		layoutChanged := setAvailability(message, available && s.Saves.Pending && !s.Job.Active())
		layoutChanged = saveVisibility(selection, ready) || layoutChanged || previewChanged
		exportText := "Export all…"
		if exportTitle != all {
			exportText = "Export title…"
		}
		if export.Text != exportText {
			export.SetText(exportText)
		}
		setToolEnabled(refresh, available && !s.Job.Active() && !s.Saves.Pending)
		setToolEnabled(profile, ready)
		setToolEnabled(chooseTitle, ready)
		setToolEnabled(export, ready && matches > 0)
		setToolEnabled(chooseBackup, ready && !checking)

		remap := userCount == 1 && len(restoreChoices) > 1
		if !remap || !slices.ContainsFunc(restoreChoices, func(choice saveChoice) bool { return choice.id == target }) {
			target = all
		}
		setSaveChoices(profileTarget, restoreChoices, target)
		layoutChanged = saveVisibility(targetRow, remap) || layoutChanged
		setToolEnabled(profileTarget, ready && remap)
		summary := ""
		if checking {
			summary = "Verifying backup…"
		} else if entriesCount != 0 {
			summary = saveCount(entriesCount) + " across " + saveTitleCount(titleCount)
		}
		mappingErr := s.Saves.CheckRestoreProfiles(archive, target)
		if ready && entriesCount > 0 && mappingErr != nil {
			summary += ". " + mappingErr.Error() + "."
		}
		layoutChanged = fileSummary.Text != summary || layoutChanged
		setLabel(fileSummary, summary)
		layoutChanged = saveVisibility(fileSummary, summary != "") || layoutChanged
		setToolEnabled(restore, ready && entriesCount > 0 && mappingErr == nil)
		if layoutChanged && pane.onLayout != nil {
			pane.onLayout()
		}
	}
	t.render = append(t.render, render)
	render(t.snapshot)
	return pane
}

func saveVisibility(object fyne.CanvasObject, visible bool) bool {
	changed := object.Visible() != visible
	setToolVisible(object, visible)
	return changed
}

func saveCount(count int) string {
	if count == 1 {
		return "1 save"
	}
	return fmt.Sprintf("%d saves", count)
}

func (t *switchTools) saveJobFeedback(pane *fileToolPane) fyne.CanvasObject {
	cancel := widget.NewButton("Cancel", func() {
		if t.session != nil {
			t.session.Cancel()
			t.update()
		}
	})
	heading, name := switchProgressLabel(""), newPathLabel("")
	meter := newSwitchProgressMeter("Backup data")
	result := toolText("")
	panel := switchControlPanel(switchFieldAction(container.NewVBox(heading, name), cancel), meter.view, result)
	panel.Hide()
	var shownJob uint64
	t.render = append(t.render, func(s switchlink.Snapshot) {
		job := s.Job
		visible := job.Action == "save-export" || job.Action == "save-restore"
		layoutChanged := saveVisibility(panel, visible)
		if visible {
			label, phase, importance := switchJobState(job, s.Connected)
			if heading.Importance != importance {
				heading.Importance = importance
				heading.Refresh()
			}
			setLabel(heading, label)
			setLabel(name, job.Name)
			setToolEnabled(cancel, job.Active() && s.Connected && !job.Canceling)
			suffix := ""
			if job.Progress.FilesTotal != 0 {
				suffix = fmt.Sprintf(" · %d / %d saves", job.Progress.FilesDone, job.Progress.FilesTotal)
			}
			meter.update(job.Written, job.Total, suffix, job.Active() && s.Connected && !job.Canceling)
			message := job.Message
			if job.Active() && job.Total == 0 && job.Written > 0 {
				message = progressBytes(job.Written) + " processed" + suffix
			}
			layoutChanged = result.Text != message || layoutChanged
			setLabel(result, message)
			layoutChanged = saveVisibility(result, message != "") || layoutChanged
			next := fileToolJob{phase: phase, inputName: job.Name, progress: label}
			if pane.job == nil || pane.job.phase != phase || pane.job.inputName != job.Name || pane.job.progress != label {
				pane.job = &next
				if pane.onActivity != nil {
					pane.onActivity()
				}
			}
		} else if pane.job != nil {
			pane.job = nil
			meter.update(0, 0, "", false)
			if pane.onActivity != nil {
				pane.onActivity()
			}
		}
		if layoutChanged && pane.onLayout != nil {
			pane.onLayout()
		}
		if visible && shownJob != job.ID && pane.showFeedback != nil {
			pane.showFeedback()
		}
		if visible {
			shownJob = job.ID
		} else {
			shownJob = 0
		}
	})
	return panel
}
