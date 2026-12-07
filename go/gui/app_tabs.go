package gui

import (
	"slices"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

const lastTabPreference = "lastTab"

type appTabs struct {
	content      *fyne.Container
	page         *fyne.Container
	items        []*container.TabItem
	highlights   []*panelBackground
	picker       *widget.Select
	selected     int
	OnSelected   func(*container.TabItem)
	OnUnselected func(*container.TabItem)
}

func newAppTabs(items ...*container.TabItem) *appTabs {
	tabs := &appTabs{
		page:       container.NewStack(items[0].Content),
		items:      items,
		highlights: make([]*panelBackground, len(items)),
	}
	labels := make([]string, len(items))
	buttons := make([]fyne.CanvasObject, len(items))
	for i, item := range items {
		labels[i] = item.Text
		setToolVisible(item.Content, i == 0)
		button := widget.NewButton(item.Text, func() { tabs.SelectIndex(i) })
		button.Importance = widget.LowImportance
		selection := newPanelBackground(panelSelectionColor, theme.ColorNamePrimary)
		setToolVisible(selection, i == 0)
		tabs.highlights[i] = selection
		buttons[i] = container.NewStack(selection, button)
	}
	tabs.picker = widget.NewSelect(labels, nil)
	tabs.picker.SetSelectedIndex(0)
	tabs.picker.OnChanged = func(string) { tabs.SelectIndex(tabs.picker.SelectedIndex()) }

	rail := container.New(appTabRailLayout{},
		container.New(layout.NewCustomPaddedHBoxLayout(0), buttons...),
		container.NewStack(tabs.picker),
	)
	bar := container.NewStack(
		newPanelBackground(panelSurfaceColor, theme.ColorNameSeparator),
		container.New(layout.NewCustomPaddedLayout(5, 5, 3, 3), rail),
	)
	header := container.New(layout.NewCustomPaddedLayout(8, 0, tabContentPadding, tabContentPadding), bar)
	tabs.content = container.NewBorder(header, nil, nil, nil, tabs.page)
	return tabs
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
	t.content.Refresh()
	if t.OnSelected != nil {
		t.OnSelected(t.items[index])
	}
}

// The compact picker keeps every tab available when the complete row cannot fit.
type appTabRailLayout struct{}

func (appTabRailLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	buttons, picker := objects[0].MinSize(), objects[1].MinSize()
	return fyne.NewSize(picker.Width, max(buttons.Height, picker.Height))
}

func (appTabRailLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	buttons, picker := objects[0], objects[1]
	showButtons := size.Width >= buttons.MinSize().Width
	setToolVisible(buttons, showButtons)
	setToolVisible(picker, !showButtons)
	for _, object := range objects {
		object.Resize(size)
	}
}
