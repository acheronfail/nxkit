package gui

import (
	"context"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

const dragonBootPost = "https://gbatemp.net/threads/dragonboot-for-atmosphere-generic-rcm-tools.581600/#post-9571750"

func newPayloadDownloads(reload func()) (fyne.CanvasObject, func([]string)) {
	var rows []*payloadDownloadRow
	check := widget.NewButtonWithIcon("Check versions", theme.ViewRefreshIcon(), nil)
	list := container.NewVBox(container.NewBorder(nil, nil, nil, check, newSectionHeading("Downloads")))
	actionSize := widget.NewButtonWithIcon("Download", theme.DownloadIcon(), nil).MinSize()
	addRow := func(name, description string, status *widget.Label, secondary, action *widget.Button) {
		title := widget.NewLabelWithStyle(name, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
		details := widget.NewLabel(description)
		details.Importance = widget.LowImportance
		details.Wrapping = fyne.TextWrapWord
		status.Wrapping = fyne.TextWrapWord
		heading := container.NewBorder(nil, nil, title, nil, status)
		labels := container.NewThemeOverride(container.New(layout.NewCustomPaddedVBoxLayout(0), heading, details), rowTextTheme{theme.Current()})
		secondary.Importance = widget.LowImportance
		actions := container.NewCenter(container.NewHBox(secondary, container.NewGridWrap(actionSize, action)))
		list.Add(subtleRule())
		list.Add(container.New(layout.NewCustomPaddedLayout(4, 4, 4, 0), container.NewBorder(nil, nil, nil, actions, labels)))
	}
	var paths []string
	refresh := func(files []string) {
		paths = files
		busy := false
		for _, row := range rows {
			if row.busy {
				busy = true
				continue
			}
			row.render(paths)
		}
		if busy {
			check.Disable()
		} else {
			check.Enable()
		}
		list.Refresh()
	}
	for _, source := range payloadSources {
		row := &payloadDownloadRow{source: source, status: widget.NewLabel(""), action: widget.NewButtonWithIcon("Download", theme.DownloadIcon(), nil)}
		row.refresh = func() { refresh(paths) }
		row.action.OnTapped = func() { row.start(true, reload) }
		page := widget.NewButton("Releases", func() { showError(openExternalURL("https://github.com/" + source.repo + "/releases/latest")) })
		addRow(source.name, source.description, row.status, page, row.action)
		rows = append(rows, row)
	}
	check.OnTapped = func() {
		for _, row := range rows {
			row.start(false, reload)
		}
	}
	post := widget.NewButtonWithIcon("Open post", theme.NavigateNextIcon(), func() { showError(openExternalURL(dragonBootPost)) })
	steps := widget.NewRichTextFromMarkdown(downloadDragonBootMarkdown)
	steps.Wrapping = fyne.TextWrapWord
	steps.Hide()
	instructions := widget.NewButton("Import steps", nil)
	instructions.OnTapped = func() {
		if steps.Visible() {
			steps.Hide()
			instructions.SetText("Import steps")
		} else {
			steps.Show()
			instructions.SetText("Hide steps")
		}
		list.Refresh()
	}
	manual := widget.NewLabel("Manual import")
	manual.Importance = widget.LowImportance
	addRow("DragonBoot", "Run reboot_payload.bin from SD", manual, instructions, post)
	list.Add(steps)
	return newSectionPanel(list), refresh
}

type payloadDownloadRow struct {
	source  payloadSource
	release payloadRelease
	status  *widget.Label
	action  *widget.Button
	busy    bool
	err     error
	refresh func()
}

// Compare numeric components so 1.10 sorts after 1.9.
func payloadVersionParts(version string) []int {
	var parts []int
	for _, field := range strings.Split(version, ".") {
		n, err := strconv.Atoi(field)
		if err != nil {
			return nil
		}
		parts = append(parts, n)
	}
	return parts
}

func (s payloadSource) newestLocal(paths []string) string {
	prefix := strings.TrimSuffix(s.localName(""), ".bin")
	var newest string
	for _, path := range paths {
		name := filepath.Base(path)
		version := strings.TrimSuffix(strings.TrimPrefix(name, prefix), ".bin")
		if name == s.localName(version) && payloadVersion.MatchString(version) && slices.Compare(payloadVersionParts(version), payloadVersionParts(newest)) > 0 {
			newest = version
		}
	}
	return newest
}

func (r *payloadDownloadRow) render(paths []string) {
	local, latest := r.source.newestLocal(paths), r.release.version
	r.action.Enable()
	r.action.Importance = widget.MediumImportance
	r.action.SetIcon(theme.DownloadIcon())
	r.action.SetText("Download")
	r.status.Importance = widget.LowImportance
	text := ""
	switch {
	case r.err != nil:
		r.status.Importance = widget.DangerImportance
		text = r.err.Error()
		if latest != "" {
			r.action.SetText("Retry")
		}
	case latest == "":
		if local != "" {
			text = "In folder: " + local
		}
	case slices.Contains(paths, filepath.Join(state.PayloadDirectory, r.release.filename)):
		text = "v" + latest
		r.status.Importance = widget.SuccessImportance
		r.action.SetIcon(theme.ConfirmIcon())
		r.action.SetText("Current")
		r.action.Disable()
	case local != "" && slices.Compare(payloadVersionParts(local), payloadVersionParts(latest)) < 0:
		text = "v" + local + " → v" + latest
		r.status.Importance = widget.HighImportance
		r.action.Importance = widget.HighImportance
		r.action.SetText("Update")
	default:
		text = "Latest v" + latest
	}
	r.status.SetText(text)
}

func (r *payloadDownloadRow) start(download bool, reload func()) {
	if r.busy {
		return
	}
	r.busy = true
	r.action.Disable()
	r.status.Importance = widget.LowImportance
	r.status.SetText("Checking…")
	if download {
		r.status.SetText("Downloading…")
	}
	r.refresh()
	dir := state.PayloadDirectory
	release := r.release
	runTask(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var err error
		if !download || release.version == "" {
			release, err = r.source.latest(ctx, http.DefaultClient)
		}
		if err == nil && download {
			err = release.download(ctx, http.DefaultClient, dir)
		}
		fyne.Do(func() {
			r.busy = false
			r.release, r.err = release, err
			r.refresh()
			if download && err == nil {
				reload()
			}
		})
	})
}
