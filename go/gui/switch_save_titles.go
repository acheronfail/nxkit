package gui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/acheronfail/nxkit/lib/switchlink"
)

type saveTitle struct {
	id, name, version string
	profiles          []saveChoice
}

func saveTitles(s switchlink.Snapshot, profiles []saveChoice) []saveTitle {
	catalog := make(map[string]switchlink.Title, len(s.Titles))
	for _, title := range s.Titles {
		catalog[title.ID] = title
	}
	profileNames := make(map[string]string, len(profiles))
	for _, profile := range profiles {
		profileNames[profile.id] = profile.name
	}
	indices := make(map[string]int)
	var titles []saveTitle
	for _, entry := range s.Saves.Entries {
		index, exists := indices[entry.TitleID]
		if !exists {
			info := catalog[entry.TitleID]
			index = len(titles)
			indices[entry.TitleID] = index
			titles = append(titles, saveTitle{id: entry.TitleID, name: cmp.Or(info.Name, entry.TitleID), version: info.Version})
		}
		titles[index].profiles = append(titles[index].profiles, saveChoice{entry.ProfileID, profileNames[entry.ProfileID]})
	}
	for _, title := range titles {
		slices.SortFunc(title.profiles, func(a, b saveChoice) int { return strings.Compare(a.name, b.name) })
	}
	slices.SortFunc(titles, func(a, b saveTitle) int {
		return cmp.Or(strings.Compare(strings.ToLower(a.name), strings.ToLower(b.name)), strings.Compare(a.id, b.id))
	})
	return titles
}

func filterSaveTitles(titles []saveTitle, titleID, profileID string) []saveTitle {
	all := switchlink.AllSaves
	if titleID == all && profileID == all {
		return titles
	}
	var filtered []saveTitle
	for _, title := range titles {
		if titleID != all && title.id != titleID {
			continue
		}
		if profileID != all {
			i := slices.IndexFunc(title.profiles, func(profile saveChoice) bool { return profile.id == profileID })
			if i < 0 {
				continue
			}
			title.profiles = title.profiles[i : i+1]
		}
		filtered = append(filtered, title)
	}
	return filtered
}

func (title saveTitle) saveDetails() string {
	owners := make([]string, 0, len(title.profiles))
	for _, profile := range title.profiles {
		owners = append(owners, profile.name)
	}
	return saveCount(len(owners)) + " · " + strings.Join(owners, ", ")
}

func titleCountText(count int) string {
	if count == 1 {
		return "1 title"
	}
	return fmt.Sprintf("%d titles", count)
}

func (t *switchTools) updateSavePreview(summary *widget.Label, preview *fyne.Container, titles []saveTitle, export func(string)) int {
	const previewLimit = 3
	var count, shared int
	users := make(map[string]bool)
	for _, title := range titles {
		count += len(title.profiles)
		for _, profile := range title.profiles {
			if profile.id == switchlink.SharedSaveProfile {
				shared++
			} else {
				users[profile.id] = true
			}
		}
	}
	line := "No saves match this selection."
	if count != 0 {
		line = saveCount(count) + " across " + titleCountText(len(titles))
		if len(users) == 1 {
			line += " · 1 user"
		} else if len(users) > 1 {
			line += fmt.Sprintf(" · %d users", len(users))
		}
		if shared == 1 {
			line += " · 1 shared save"
		} else if shared > 1 {
			line += fmt.Sprintf(" · %d shared saves", shared)
		}
	}
	setLabel(summary, line)
	rows := make([]fyne.CanvasObject, 0, previewLimit+1)
	for _, title := range titles[:min(previewLimit, len(titles))] {
		label := toolHeading(title.name)
		details := toolText(title.saveDetails())
		details.Importance = widget.LowImportance
		icon := newSwitchTitleImage()
		t.updateTitleImage(icon, t.snapshot.CatalogRevision, title.id)
		var action fyne.CanvasObject
		if len(titles) > 1 {
			action = container.NewCenter(widget.NewButton("Export…", func() { export(title.id) }))
		}
		rows = append(rows, container.NewVBox(subtleRule(), container.NewBorder(nil, nil, container.NewCenter(icon), action, container.NewThemeOverride(container.New(layout.NewCustomPaddedVBoxLayout(0), label, details), rowTextTheme{theme.Current()}))))
	}
	if remaining := len(titles) - previewLimit; remaining > 0 {
		text := fmt.Sprintf("And %d more titles", remaining)
		if remaining == 1 {
			text = "And 1 more title"
		}
		more := toolText(text)
		more.Importance = widget.LowImportance
		rows = append(rows, more)
	}
	preview.Objects = rows
	preview.Refresh()
	return count
}

func (t *switchTools) chooseSaveTitle(choices []saveTitle, onChosen func(string), onClosed func()) func(switchlink.Snapshot, []saveTitle, bool) {
	session := t.session
	catalogRevision, artworkRevision := t.snapshot.CatalogRevision, t.snapshot.ArtworkRevision
	filtered := choices
	search := widget.NewEntry()
	search.SetPlaceHolder("Search by title name or ID")
	empty := toolText("No matching titles.")
	results := widget.NewList(func() int { return len(filtered) }, func() fyne.CanvasObject {
		icon := newSwitchTitleImage()
		name := switchProgressLabel("")
		name.TextStyle.Bold = true
		detail := switchProgressLabel("")
		detail.Importance = widget.LowImportance
		text := container.New(layout.NewCustomPaddedVBoxLayout(0), name, detail)
		return container.New(layout.NewBorderLayout(nil, nil, icon, nil), icon, text)
	}, func(i widget.ListItemID, item fyne.CanvasObject) {
		title := filtered[i]
		row := item.(*fyne.Container)
		labels := row.Objects[1].(*fyne.Container).Objects
		name := title.name
		if title.name != title.id {
			name += " · " + title.id
		}
		if title.version != "" {
			name += " · " + title.version
		}
		setLabel(labels[0].(*widget.Label), name)
		setLabel(labels[1].(*widget.Label), title.saveDetails())
		t.updateTitleImage(row.Objects[0].(*canvas.Image), catalogRevision, title.id)
	})
	filter := func(query string) {
		query = strings.ToLower(strings.TrimSpace(query))
		filtered = nil
		for _, title := range choices {
			if strings.Contains(strings.ToLower(title.name), query) || strings.Contains(title.id, query) {
				filtered = append(filtered, title)
			}
		}
		results.UnselectAll()
		results.Refresh()
		results.ScrollToTop()
		setToolVisible(empty, len(filtered) == 0)
	}
	search.OnChanged = filter
	all := widget.NewButton("All titles", nil)
	picker := dialog.NewCustom("Choose a title", "Cancel",
		container.NewBorder(container.NewVBox(switchFieldAction(search, all), empty), nil, nil, nil, results), mainWindow)
	selectTitle := func(id string) {
		picker.Hide()
		onChosen(id)
	}
	all.OnTapped = func() { selectTitle(switchlink.AllSaves) }
	results.OnSelected = func(i widget.ListItemID) { selectTitle(filtered[i].id) }
	picker.SetOnClosed(onClosed)
	setToolVisible(empty, len(filtered) == 0)
	picker.Resize(fyne.NewSize(min(540, mainWindow.Canvas().Size().Width-12), 390))
	picker.Show()
	mainWindow.Canvas().Focus(search)
	return func(s switchlink.Snapshot, titles []saveTitle, changed bool) {
		if t.session != session || !s.Connected {
			picker.Hide()
			return
		}
		refreshArtwork := artworkRevision != s.ArtworkRevision || catalogRevision != s.CatalogRevision
		catalogRevision, artworkRevision = s.CatalogRevision, s.ArtworkRevision
		if changed {
			choices = titles
			filter(search.Text)
		} else if refreshArtwork {
			results.Refresh()
		}
	}
}
