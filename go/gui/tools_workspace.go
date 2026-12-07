package gui

import (
	"fmt"
	"image/color"
	"iter"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

const (
	toolsPickerWidth         = 208
	toolsWideLayout          = 620
	toolsPaneGap             = 14
	toolsCompactPickerHeight = 148
	toolsPickerTrailingInset = 4
)

type toolsPickerGroup struct {
	heading string
	items   []toolsPickerItem
}

type toolsPickerItem struct {
	title       string
	description fyne.CanvasObject
	panes       []*fileToolPane
	modes       []string
	drop        func(*fileToolPane, string)
}

func singleToolItem(pane *fileToolPane) toolsPickerItem {
	return toolsPickerItem{title: pane.title, description: toolText(pane.description), panes: []*fileToolPane{pane}}
}

func newToolsWorkspace(groups ...toolsPickerGroup) fyne.CanvasObject {
	type activityEntry struct {
		pane     *fileToolPane
		link     *widget.Button
		filename *widget.Label
		row      *fyne.Container
		rule     *widget.Separator
	}
	type toolChoice struct {
		item      toolsPickerItem
		pane      *fileToolPane
		selection *panelBackground
		outline   *panelBackground
		badge     *widget.Label
		spinner   *widget.Activity
		modes     *widget.RadioGroup
		entries   []activityEntry
	}

	pickerLayout := &toolsPickerLayout{columns: 1}
	picker := container.New(pickerLayout)
	pickerContent := container.New(layout.NewCustomPaddedLayout(0, 0, 0, toolsPickerTrailingInset), picker)
	pickerScroll := container.NewVScroll(pickerContent)
	pickerPanel := newSectionPanel(pickerScroll)
	var choices []*toolChoice
	var selected *toolChoice
	activityRows := container.NewVBox()
	drawer := newSectionPanel(activityRows)
	drawer.Hide()
	detail := container.NewStack()
	modeSlot := container.NewStack()
	modeSlot.Hide()
	scroll := container.NewVScroll(container.New(layout.NewCustomPaddedLayout(2, 6, 1, 8),
		container.New(layout.NewCustomPaddedVBoxLayout(10), drawer, modeSlot, detail)))
	activity := widget.NewButtonWithIcon("Activity", theme.HistoryIcon(), nil)
	activity.Hide()

	title := newPageTitleSegment("")
	titleText := widget.NewRichText(title)
	titleText.Wrapping = fyne.TextWrapWord
	description := container.NewStack()
	header := container.New(layout.NewCustomPaddedVBoxLayout(6),
		container.NewBorder(nil, nil, nil, container.NewVBox(activity), titleText),
		description,
	)
	workArea := container.New(toolsWorkAreaLayout{}, header, scroll)
	workspace := container.New(toolsWorkspaceLayout{picker: picker, grid: pickerLayout, scroll: pickerScroll},
		pickerPanel, workArea)
	content := newPaddedTabContent(workspace)

	selectPane := func(choice *toolChoice, pane *fileToolPane) {
		drawer.Hide()
		if selected != choice {
			if selected != nil {
				selected.selection.Hide()
				selected.outline.Hide()
			}
			selected = choice
			choice.selection.Show()
			choice.outline.Show()
			title.Text = choice.item.title
			titleText.Refresh()
			description.Objects = []fyne.CanvasObject{choice.item.description}
			modeSlot.Objects = nil
			if choice.modes != nil {
				modeSlot.Objects = []fyne.CanvasObject{choice.modes}
			}
			setToolVisible(modeSlot, choice.modes != nil)
		}
		choice.pane = pane
		detail.Objects = []fyne.CanvasObject{pane.region}
		if choice.modes != nil {
			for i, candidate := range choice.item.panes {
				if candidate == pane && choice.modes.Selected != choice.item.modes[i] {
					choice.modes.SetSelected(choice.item.modes[i])
					break
				}
			}
		}
		pane.refresh()
		content.Refresh()
		scroll.ScrollToTop()
	}
	updateActivity := func() {
		count := 0
		layoutChanged := false
		for _, choice := range choices {
			active := false
			var jobs int
			var status string
			for _, entry := range choice.entries {
				job := entry.pane.job
				visible := job != nil
				setToolVisible(entry.rule, visible && count > 0)
				if visible != entry.row.Visible() {
					setToolVisible(entry.row, visible)
					layoutChanged = true
				}
				if !visible {
					continue
				}
				count++
				jobs++
				active = active || job.running()
				status = job.activityStatus()
				if label := entry.pane.title + " · " + status; label != entry.link.Text {
					entry.link.SetText(label)
				}
				setLabel(entry.filename, job.inputName)
			}
			if active != choice.spinner.Visible() {
				if active {
					choice.spinner.Show()
					choice.spinner.Start()
				} else {
					choice.spinner.Stop()
					choice.spinner.Hide()
				}
			}
			badgeVisible := jobs > 0 && !active
			if badgeVisible != choice.badge.Visible() {
				setToolVisible(choice.badge, badgeVisible)
				layoutChanged = true
			}
			if badgeVisible {
				if jobs > 1 {
					status = fmt.Sprintf("%d jobs", jobs)
				}
				setLabel(choice.badge, status)
			}
		}
		text := fmt.Sprintf("Activity (%d)", count)
		if activity.Text != text {
			activity.SetText(text)
		}
		setToolVisible(activity, count > 0)
		if count == 0 {
			drawer.Hide()
		}
		if layoutChanged {
			content.Refresh()
		} else if drawer.Visible() {
			drawer.Refresh()
		}
	}
	activity.OnTapped = func() {
		setToolVisible(drawer, !drawer.Visible())
		if drawer.Visible() {
			scroll.ScrollToTop()
		}
		content.Refresh()
	}

	dropOnChoice := func(choice *toolChoice, path string) {
		if choice.item.drop != nil {
			choice.item.drop(choice.pane, path)
		} else {
			choice.pane.drop(path)
		}
	}
	var targets []*toolDropTarget
	addTool := func(item toolsPickerItem) {
		choice := &toolChoice{item: item, pane: item.panes[0]}
		choices = append(choices, choice)
		button := widget.NewButton(item.title, func() { selectPane(choice, choice.pane) })
		button.Alignment = widget.ButtonAlignLeading
		button.Importance = widget.LowImportance
		choice.selection = newPanelBackground(panelSelectionColor, "")
		choice.selection.Hide()
		choice.outline = newPanelBackground("", theme.ColorNamePrimary)
		choice.outline.Hide()
		choice.badge = widget.NewLabel("")
		choice.badge.Truncation = fyne.TextTruncateEllipsis
		choice.badge.TextStyle.Italic = true
		choice.badge.Hide()
		choice.spinner = widget.NewActivity()
		choice.spinner.Hide()
		indicator := container.NewGridWrap(fyne.NewSquareSize(14), choice.spinner)
		indicatorSlot := container.New(layout.NewCustomPaddedLayout(0, 0, 0, 6), container.NewCenter(indicator))
		control := container.NewThemeOverride(button, toolsPickerButtonTheme{Theme: theme.Current()})
		indicatorOverlay := container.NewBorder(nil, nil, nil, indicatorSlot, layout.NewSpacer())
		row := container.NewVBox(container.NewStack(choice.selection, control, choice.outline, indicatorOverlay), choice.badge)
		picker.Add(row)

		if len(item.modes) > 0 {
			choice.modes = widget.NewRadioGroup(item.modes, func(mode string) {
				for i, label := range item.modes {
					if label == mode && choice.pane != item.panes[i] {
						selectPane(choice, item.panes[i])
						break
					}
				}
			})
			choice.modes.Horizontal, choice.modes.Required = true, true
			choice.modes.SetSelected(item.modes[0])
		}

		for _, pane := range item.panes {
			link := widget.NewButtonWithIcon(pane.title, theme.NavigateNextIcon(), nil)
			link.OnTapped = func() {
				restoreToolFocus(link, button)
				selectPane(choice, pane)
			}
			link.Alignment = widget.ButtonAlignLeading
			link.Importance = widget.LowImportance
			filename := newPathLabel("")
			row := container.NewBorder(nil, nil, link, nil, filename)
			row.Hide()
			rule := widget.NewSeparator()
			rule.Hide()
			activityRows.Add(rule)
			activityRows.Add(row)
			choice.entries = append(choice.entries, activityEntry{pane: pane, link: link, filename: filename, row: row, rule: rule})

			pane.onActivity = updateActivity
			pane.activate = func() { selectPane(choice, pane) }
			pane.onLayout = func() {
				if selected == choice && choice.pane == pane {
					content.Refresh()
				}
			}
			pane.showFeedback = func() {
				if selected == choice && choice.pane == pane {
					scroll.ScrollToTop()
				}
			}
		}

		target := newToolDropTarget(row, func(path string) {
			selectPane(choice, choice.pane)
			dropOnChoice(choice, path)
		})
		target.onInvalid = func(message string) {
			selectPane(choice, choice.pane)
			if choice.pane.onInvalid != nil {
				choice.pane.onInvalid(message)
			}
		}
		targets = append(targets, target)
	}
	for i, group := range groups {
		if i > 0 {
			picker.Add(widget.NewSeparator())
		}
		picker.Add(newSectionHeading(group.heading))
		for _, item := range group.items {
			addTool(item)
		}
	}

	selectPane(choices[0], choices[0].pane)
	activeTarget := newToolDropTarget(workArea, func(path string) { dropOnChoice(selected, path) })
	activeTarget.onInvalid = func(message string) {
		if reject := selected.pane.onInvalid; reject != nil {
			reject(message)
		}
	}
	if mainWindow != nil {
		registerWindowDropHandler(windowDropHandlerTools, func(position fyne.Position, uris []fyne.URI) {
			if positionInObject(position, pickerScroll) {
				handleToolDrop(position, uris, targets)
				return
			}
			handleToolDrop(position, uris, []*toolDropTarget{activeTarget})
		})
	}
	return content
}

type toolsPickerButtonTheme struct{ fyne.Theme }

func (t toolsPickerButtonTheme) Color(name fyne.ThemeColorName, variant fyne.ThemeVariant) color.Color {
	if name == theme.ColorNameHover || name == theme.ColorNamePressed {
		return t.Theme.Color(panelSelectionColor, variant)
	}
	return t.Theme.Color(name, variant)
}

func (t toolsPickerButtonTheme) Size(name fyne.ThemeSizeName) float32 {
	if name == theme.SizeNameInputRadius {
		return panelCornerRadius
	}
	return t.Theme.Size(name)
}

type toolsWorkAreaLayout struct{}

func (toolsWorkAreaLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	header, body := objects[0].MinSize(), objects[1].MinSize()
	return fyne.NewSize(max(header.Width, body.Width), header.Height+theme.Padding()+body.Height)
}

func (toolsWorkAreaLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	header, body := objects[0], objects[1]
	// Give the description its new width before measuring its wrapped height.
	header.Resize(fyne.NewSize(size.Width, header.MinSize().Height))
	headerHeight := header.MinSize().Height
	header.Resize(fyne.NewSize(size.Width, headerHeight))
	offset := headerHeight + theme.Padding()
	body.Move(fyne.NewPos(0, offset))
	body.Resize(fyne.NewSize(size.Width, max(0, size.Height-offset)))
}

// Each column can scroll independently when the window has limited height.
type toolsWorkspaceLayout struct {
	picker *fyne.Container
	grid   *toolsPickerLayout
	scroll *container.Scroll
}

func (l toolsWorkspaceLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	detail := objects[1].MinSize()
	pickerWidth := toolsPickerGridSize(l.picker.Objects, 1).Width + 2*panelInset + toolsPickerTrailingInset
	return fyne.NewSize(max(pickerWidth, detail.Width), 2*panelInset+toolsPaneGap+detail.Height)
}

func (l toolsWorkspaceLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	panel, detail := objects[0], objects[1]
	panel.Move(fyne.NewPos(0, 0))

	wide := size.Width >= toolsWideLayout
	panelWidth, heightLimit, columns := size.Width, size.Height, 1
	if wide {
		panelWidth = max(toolsPickerWidth, toolsPickerGridSize(l.picker.Objects, 1).Width+2*panelInset+toolsPickerTrailingInset)
	} else {
		columns = toolsPickerColumns(l.picker.Objects, size.Width-2*panelInset-toolsPickerTrailingInset)
		// Leave room for the active tool and its controls below the picker.
		heightLimit = min(heightLimit/3, toolsCompactPickerHeight)
	}
	gridChanged := columns != l.grid.columns
	l.grid.columns = columns
	panelHeight := min(toolsPickerGridSize(l.picker.Objects, columns).Height+2*panelInset, heightLimit)
	panel.Resize(fyne.NewSize(panelWidth, panelHeight))
	if gridChanged {
		l.scroll.Refresh()
	}

	if wide {
		detail.Move(fyne.NewPos(panelWidth+toolsPaneGap, 0))
		detail.Resize(fyne.NewSize(size.Width-panelWidth-toolsPaneGap, size.Height))
	} else {
		detail.Move(fyne.NewPos(0, panelHeight+toolsPaneGap))
		detail.Resize(fyne.NewSize(size.Width, max(0, size.Height-panelHeight-toolsPaneGap)))
	}
}

type toolsPickerLayout struct {
	columns int
}

const toolsPickerRowGap = 6

func (l *toolsPickerLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	return toolsPickerGridSize(objects, l.columns)
}

func toolsPickerGridSize(objects []fyne.CanvasObject, columns int) fyne.Size {
	var minWidth, height float32
	for row := range toolsPickerRows(objects, columns) {
		size := pickerCellSize(row)
		minWidth = max(minWidth, float32(len(row))*size.Width+float32(len(row)-1)*theme.Padding())
		height += size.Height + toolsPickerRowGap
	}
	return fyne.NewSize(minWidth, max(0, height-toolsPickerRowGap))
}

func (l *toolsPickerLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	gap := theme.Padding()
	y := float32(0)
	for row := range toolsPickerRows(objects, l.columns) {
		width := (size.Width - float32(len(row)-1)*gap) / float32(len(row))
		height := pickerCellSize(row).Height
		for i, object := range row {
			object.Move(fyne.NewPos(float32(i)*(width+gap), y))
			object.Resize(fyne.NewSize(width, height))
		}
		y += height + toolsPickerRowGap
	}
}

func toolsPickerColumns(objects []fyne.CanvasObject, width float32) int {
	for columns := 3; columns > 1; columns-- {
		if toolsPickerGridSize(objects, columns).Width <= width {
			return columns
		}
	}
	return 1
}

func toolsPickerRows(objects []fyne.CanvasObject, columns int) iter.Seq[[]fyne.CanvasObject] {
	return func(yield func([]fyne.CanvasObject) bool) {
		for len(objects) > 0 {
			count := 1
			// Buttons are wrapped in containers. Headings and dividers take a full row.
			if _, tool := objects[0].(*fyne.Container); tool {
				for count < columns && count < len(objects) {
					if _, next := objects[count].(*fyne.Container); !next {
						break
					}
					count++
				}
			}
			if !yield(objects[:count]) {
				return
			}
			objects = objects[count:]
		}
	}
}

func pickerCellSize(objects []fyne.CanvasObject) fyne.Size {
	var size fyne.Size
	for _, object := range objects {
		size = size.Max(object.MinSize())
	}
	return size
}
