package gui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"
	"github.com/acheronfail/nxkit/lib/switchlink"
)

type sdUpload struct {
	source, name, alternative string
	folder, conflict          bool
}

// Reserve names for the whole drop, including duplicates from different
// local directories. Only existing regular files can be replaced.
func planSDUploads(paths []string, existing []switchlink.SDEntry) ([]sdUpload, int, bool, error) {
	occupied := make(map[string]bool)
	for _, e := range existing {
		occupied[strings.ToLower(e.Name)] = !e.IsFolder
	}
	var plan []sdUpload
	conflicts, replace := 0, true
	for _, src := range paths {
		info, err := os.Stat(src)
		if err != nil {
			return nil, 0, false, err
		}
		name := filepath.Base(src)
		item := sdUpload{source: src, name: name, alternative: name, folder: info.IsDir()}
		key := strings.ToLower(name)
		if file, exists := occupied[key]; exists {
			item.conflict = true
			conflicts++
			replace = replace && file && !item.folder
			ext := ""
			if !item.folder {
				ext = filepath.Ext(name)
				if ext == name {
					ext = ""
				}
			}
			for i := 2; ; i++ {
				item.alternative = fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, ext), i, ext)
				if _, taken := occupied[strings.ToLower(item.alternative)]; !taken {
					break
				}
			}
		}
		occupied[key] = false
		occupied[strings.ToLower(item.alternative)] = false
		plan = append(plan, item)
	}
	return plan, conflicts, replace, nil
}

func (t *switchTools) uploadSD(paths []string, folder string, archive, overwrite bool, feedback, report func(string)) {
	s := t.session
	snapshot := s.Snapshot()
	listing := snapshot.Folders
	if listing.Path != folder || listing.Pending || listing.Error != "" {
		listing.Entries = nil
	}
	plan, count, replace, err := planSDUploads(paths, listing.Entries)
	if err != nil {
		feedback(err.Error())
		return
	}
	run := func(choice string) {
		if t.session != s || s.Snapshot().Folders.Revision != listing.Revision {
			feedback("The destination changed. Review the folder and try again.")
			return
		}
		var jobs []func() error
		for _, item := range plan {
			if item.conflict && choice == "Skip existing" {
				continue
			}
			jobs = append(jobs, func() error {
				if overwrite || item.conflict && choice == "Replace files" {
					return s.ReplaceFile(item.source, folder)
				}
				name := item.name
				if item.conflict {
					name = item.alternative
				}
				if item.folder {
					return s.CopyFolderAs(item.source, folder, name, archive)
				}
				return s.CopyFileAs(item.source, folder, name)
			})
		}
		feedback("")
		report("")
		switch len(jobs) {
		case 0:
			report("All items skipped.")
		case 1:
			if err := jobs[0](); err != nil {
				feedback(err.Error())
				return
			}
			t.update()
		default:
			t.startBatch(jobs, report)
		}
	}
	if count == 0 {
		run("")
		return
	}
	showUploadConflicts(plan, count, replace && snapshot.Device.FileReplace, run)
}

func showUploadConflicts(plan []sdUpload, count int, replace bool, run func(string)) {
	message := fmt.Sprintf("%d names already in use. Keep both to number the new copies.", count)
	if count == 1 {
		for _, item := range plan {
			if item.conflict {
				message = fmt.Sprintf("%s already exists. Keep both to save the incoming copy as %s.", item.name, item.alternative)
				break
			}
		}
	}
	var prompt *dialog.CustomDialog
	actions := container.NewVBox()
	add := func(text string, importance widget.Importance) {
		button := widget.NewButton(text, func() { prompt.Hide(); run(text) })
		button.Importance = importance
		actions.Add(button)
	}
	add("Keep both", widget.HighImportance)
	add("Skip existing", widget.MediumImportance)
	if replace {
		add("Replace files", widget.DangerImportance)
	}
	prompt = dialog.NewCustom("Matching names", "Cancel", container.NewVBox(toolText(message), actions), mainWindow)
	prompt.Resize(fyne.NewSize(435, 295))
	prompt.Show()
}
