package gui

import (
	"image/color"
	"slices"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

const lastTabPreference = "lastTab"

type appTabs struct {
	content, rail                *fyne.Container
	rows                         map[*container.TabItem]*fyne.Container
	spinners                     map[*container.TabItem]*widget.Activity
	scroll                       *container.Scroll
	connection, activity         *fyne.Container
	page                         *fyne.Container
	items                        []*container.TabItem
	highlights                   []*panelBackground
	picker                       *widget.Select
	selected                     int
	onChange                     func(*container.TabItem)
	connectionMenu, activityMenu headerPopover
	dropOnSidebar                func(fyne.Position, []fyne.URI)
	OnSelected                   func(*container.TabItem)
	OnUnselected                 func(*container.TabItem)
}

func newAppTabs(items ...*container.TabItem) *appTabs {
	t := &appTabs{
		items: items, page: container.NewStack(items[0].Content),
		rows:     map[*container.TabItem]*fyne.Container{},
		spinners: map[*container.TabItem]*widget.Activity{},
	}
	labels := make([]string, len(items))
	list := container.New(layout.NewCustomPaddedVBoxLayout(3))
	var settings fyne.CanvasObject
	icons := map[string]fyne.Resource{
		"Installed titles": theme.GridIcon(), "Install titles": theme.DownloadIcon(), "SD card": theme.FolderOpenIcon(), "Save backups": theme.DocumentSaveIcon(),
		"Inspect package": theme.SearchIcon(), "Convert package": theme.SearchReplaceIcon(), "Split & rejoin": theme.ContentCutIcon(), "NAND Explorer": theme.StorageIcon(),
		"Inspect NRO": theme.FileApplicationIcon(), "NRO Forwarder": theme.ComputerIcon(), "Payload Injector": theme.UploadIcon(), "Settings": theme.SettingsIcon(),
	}
	for i, item := range items {
		labels[i] = item.Text
		setToolVisible(item.Content, i == 0)
		button := widget.NewButtonWithIcon(item.Text, icons[item.Text], func() { t.SelectIndex(i) })
		button.Alignment = widget.ButtonAlignLeading
		button.Importance = widget.LowImportance

		bg := newPanelBackground(panelSelectionColor, "")
		setToolVisible(bg, i == 0)
		t.highlights = append(t.highlights, bg)
		spinner := widget.NewActivity()
		spinner.Hide()
		t.spinners[item] = spinner
		mark := container.NewGridWrap(fyne.NewSquareSize(13), spinner)
		row := container.NewStack(navigationButton(button, bg), container.NewBorder(nil, nil, nil, container.NewCenter(mark), layout.NewSpacer()))
		t.rows[item] = row
		switch item.Text {
		case "Installed titles":
			list.Add(newSectionHeading("Switch"))
		case "Inspect package":
			list.Add(newSectionHeading("Files"))
		case "Inspect NRO":
			list.Add(newSectionHeading("Homebrew"))
		case "Settings":
			settings = row
			continue
		}
		list.Add(row)
	}
	t.picker = widget.NewSelect(labels, nil)
	t.picker.PlaceHolder = "Tools"
	t.picker.SetSelectedIndex(0)
	t.picker.OnChanged = func(name string) {
		if name != "" {
			t.SelectIndex(t.picker.SelectedIndex())
		}
	}
	t.scroll = container.NewVScroll(list)
	logo := func(name string, c fyne.ThemeColorName) *widget.TextSegment {
		return &widget.TextSegment{Text: name, Style: widget.RichTextStyle{Inline: true, TextStyle: fyne.TextStyle{Bold: true}, ColorName: c, SizeName: theme.SizeNameHeadingText}}
	}
	brand := widget.NewRichText(logo("NX", theme.ColorNamePrimary), logo("Kit", theme.ColorNameError))
	surface := newPanelBackground(panelSurfaceColor, "")
	surface.cornerRadius = 0
	t.rail = container.NewStack(surface, container.New(layout.NewCustomPaddedLayout(11, 12, 11, 11), container.NewBorder(brand, settings, nil, nil, t.scroll)))
	t.connection = container.NewStack()
	t.activity = container.NewStack()

	pickerWidth := canvas.NewRectangle(color.Transparent)
	pickerWidth.SetMinSize(fyne.NewSize(162, 1))
	pickerSlot := container.NewStack(pickerWidth, t.picker)
	bar := container.New(layout.NewCustomPaddedLayout(10, 10, 14, 16), container.NewBorder(nil, nil, container.NewHBox(pickerSlot, t.connection), t.activity))
	header := container.NewVBox(bar, subtleRule())
	work := container.NewBorder(header, nil, nil, nil, t.page)
	t.content = container.New(&sidebarLayout{tabs: t, pickerSlot: pickerSlot}, t.rail, work)
	return t
}

func navigationButton(button *widget.Button, bg *panelBackground) fyne.CanvasObject {
	return container.NewStack(bg, container.NewThemeOverride(button, navTheme{theme.Current(), bg}))
}

type navTheme struct {
	fyne.Theme
	highlight *panelBackground
}

func (t navTheme) Color(name fyne.ThemeColorName, v fyne.ThemeVariant) color.Color {
	if name == theme.ColorNameForeground && t.highlight.Visible() {
		return t.Theme.Color(theme.ColorNamePrimary, v)
	}
	return t.Theme.Color(name, v)
}

func (t navTheme) Size(name fyne.ThemeSizeName) float32 {
	if name == theme.SizeNameInnerPadding {
		return 8
	}
	return t.Theme.Size(name)
}

func subtleRule() fyne.CanvasObject {
	rule := newPanelBackground(fileListBorderColor, "")
	rule.cornerRadius = 0
	height := canvas.NewRectangle(color.Transparent)
	height.SetMinSize(fyne.NewSize(1, 1))
	return container.NewStack(rule, height)
}

func (t *appTabs) rememberSelection(preferences fyne.Preferences, onSelected func(*container.TabItem)) {
	savedTab := preferences.String(lastTabPreference)
	for index, item := range t.items {
		if item.Text == savedTab {
			t.SelectIndex(index)
			break
		}
	}
	onSelected(t.items[t.selected])
	t.OnSelected = func(item *container.TabItem) {
		preferences.SetString(lastTabPreference, item.Text)
		onSelected(item)
	}
}

func (t *appTabs) Select(item *container.TabItem) {
	t.SelectIndex(slices.Index(t.items, item))
}

func (t *appTabs) SelectIndex(index int) {
	t.dismissPopovers()
	if index < 0 || index >= len(t.items) || index == t.selected {
		return
	}
	previous := t.selected
	if t.OnUnselected != nil {
		t.OnUnselected(t.items[previous])
	}
	t.selected = index
	t.highlights[previous].Hide()
	t.highlights[index].Show()
	t.picker.SetSelectedIndex(index)
	t.items[previous].Content.Hide()
	t.items[index].Content.Show()
	t.page.Objects = []fyne.CanvasObject{t.items[index].Content}
	if t.onChange != nil {
		t.onChange(t.items[index])
	}
	t.content.Refresh()
	if t.OnSelected != nil {
		t.OnSelected(t.items[index])
	}
}

type sidebarLayout struct {
	tabs       *appTabs
	pickerSlot *fyne.Container
}

func (*sidebarLayout) MinSize([]fyne.CanvasObject) fyne.Size { return fyne.NewSize(540, 400) }

func (l *sidebarLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	rail, work := objects[0], objects[1]
	wide := size.Width >= 840 && size.Height >= 640
	setToolVisible(rail, wide)
	setToolVisible(l.pickerSlot, !wide)
	setToolVisible(l.tabs.picker, !wide)
	var width float32
	if wide {
		width = 202
		rail.Resize(fyne.NewSize(width, size.Height))
	}
	work.Move(fyne.NewPos(width, 0))
	work.Resize(fyne.NewSize(size.Width-width, size.Height))
	l.tabs.connectionMenu.fit()
	l.tabs.activityMenu.fit()
}
