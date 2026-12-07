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
	panes   []*fileToolPane
}

func newToolsWorkspace(groups ...toolsPickerGroup) fyne.CanvasObject {
	type toolChoice struct {
		selection    *panelBackground
		outline      *panelBackground
		badge        *widget.Label
		spinner      *widget.Activity
		activityLink *widget.Button
		filename     *widget.Label
		activityRow  *fyne.Container
		activityRule *widget.Separator
	}
	var panes []*fileToolPane
	for _, group := range groups {
		panes = append(panes, group.panes...)
	}
	pickerLayout := &toolsPickerLayout{columns: 1}
	picker := container.New(pickerLayout)
	pickerContent := container.New(layout.NewCustomPaddedLayout(0, 0, 0, toolsPickerTrailingInset), picker)
	pickerScroll := container.NewVScroll(pickerContent)
	pickerPanel := newSectionPanel(pickerScroll)
	choices := make([]toolChoice, len(panes))
	selected := 0
	activityRows := container.NewVBox()
	drawer := newSectionPanel(activityRows)
	drawer.Hide()
	detail := container.NewStack(panes[selected].region)
	scroll := container.NewVScroll(container.New(layout.NewCustomPaddedLayout(2, 6, 1, 8),
		container.New(layout.NewCustomPaddedVBoxLayout(10), drawer, detail)))
	activity := widget.NewButtonWithIcon("Activity", theme.HistoryIcon(), nil)
	activity.Hide()

	title := newPageTitleSegment(panes[selected].title)
	titleText := widget.NewRichText(title)
	titleText.Wrapping = fyne.TextWrapWord
	description := toolText(panes[selected].description)
	header := container.New(layout.NewCustomPaddedVBoxLayout(6),
		container.NewBorder(nil, nil, nil, container.NewVBox(activity), titleText),
		description,
	)
	workArea := container.New(toolsWorkAreaLayout{}, header, scroll)
	workspace := container.New(toolsWorkspaceLayout{picker: picker, grid: pickerLayout, scroll: pickerScroll},
		pickerPanel, workArea)
	content := newPaddedTabContent(workspace)

	selectTool := func(index int) {
		drawer.Hide()
		if selected != index {
			choices[selected].selection.Hide()
			choices[selected].outline.Hide()
			selected = index
			choices[selected].selection.Show()
			choices[selected].outline.Show()
			title.Text = panes[selected].title
			titleText.Refresh()
			description.SetText(panes[selected].description)
			detail.Objects = []fyne.CanvasObject{panes[selected].region}
		}
		panes[selected].refresh()
		content.Refresh()
		scroll.ScrollToTop()
	}
	updateActivity := func() {
		count := 0
		layoutChanged := false
		for i, pane := range panes {
			choice := choices[i]
			job := pane.job
			visible := job != nil
			running := job.running()
			setToolVisible(choice.activityRule, visible && count > 0)
			if visible != choice.activityRow.Visible() {
				setToolVisible(choice.activityRow, visible)
				layoutChanged = true
			}
			badgeVisible := visible && !running
			if badgeVisible != choice.badge.Visible() {
				setToolVisible(choice.badge, badgeVisible)
				layoutChanged = true
			}
			if running != choice.spinner.Visible() {
				if running {
					choice.spinner.Show()
					choice.spinner.Start()
				} else {
					choice.spinner.Stop()
					choice.spinner.Hide()
				}
			}
			if !visible {
				continue
			}
			count++
			state := job.activityStatus()
			if badgeVisible {
				setLabel(choice.badge, state)
			}
			if text := pane.title + " · " + state; text != choice.activityLink.Text {
				choice.activityLink.SetText(text)
			}
			if choice.filename.Text != job.inputName {
				choice.filename.SetText(job.inputName)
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

	targets := make([]*toolDropTarget, 0, len(panes))
	addTool := func(i int, pane *fileToolPane) {
		button := widget.NewButton(pane.title, func() { selectTool(i) })
		button.Alignment = widget.ButtonAlignLeading
		button.Importance = widget.LowImportance
		selection := newPanelBackground(panelSelectionColor, "")
		setToolVisible(selection, i == selected)
		outline := newPanelBackground("", theme.ColorNamePrimary)
		setToolVisible(outline, i == selected)
		badge := widget.NewLabel("")
		badge.Truncation = fyne.TextTruncateEllipsis
		badge.TextStyle.Italic = true
		badge.Hide()
		spinner := widget.NewActivity()
		spinner.Hide()
		indicator := container.NewGridWrap(fyne.NewSquareSize(14), spinner)
		indicatorSlot := container.New(layout.NewCustomPaddedLayout(0, 0, 0, 6), container.NewCenter(indicator))
		control := container.NewThemeOverride(button, toolsPickerButtonTheme{Theme: theme.Current()})
		indicatorOverlay := container.NewBorder(nil, nil, nil, indicatorSlot, layout.NewSpacer())
		item := container.NewVBox(container.NewStack(selection, control, outline, indicatorOverlay), badge)
		picker.Add(item)

		link := widget.NewButtonWithIcon(pane.title, theme.NavigateNextIcon(), func() {
			restoreToolFocus(choices[i].activityLink, button)
			selectTool(i)
		})
		link.Alignment = widget.ButtonAlignLeading
		link.Importance = widget.LowImportance
		filename := newPathLabel("")
		row := container.NewBorder(nil, nil, link, nil, filename)
		row.Hide()
		rule := widget.NewSeparator()
		rule.Hide()
		activityRows.Add(rule)
		activityRows.Add(row)
		choices[i] = toolChoice{
			selection: selection, outline: outline, badge: badge, spinner: spinner,
			activityLink: link, filename: filename, activityRow: row, activityRule: rule,
		}

		target := newToolDropTarget(item, func(path string) {
			selectTool(i)
			pane.drop(path)
		})
		target.onInvalid = func(message string) {
			selectTool(i)
			if pane.onInvalid != nil {
				pane.onInvalid(message)
			}
		}
		targets = append(targets, target)

		pane.onActivity = updateActivity
		pane.activate = func() { selectTool(i) }
		pane.onLayout = func() {
			if selected == i {
				content.Refresh()
			}
		}
		pane.showFeedback = func() {
			if selected == i {
				scroll.ScrollToTop()
			}
		}
	}
	index := 0
	for i, group := range groups {
		if i > 0 {
			picker.Add(widget.NewSeparator())
		}
		picker.Add(newSectionHeading(group.heading))
		for _, pane := range group.panes {
			addTool(index, pane)
			index++
		}
	}

	activeTarget := newToolDropTarget(workArea, func(path string) { panes[selected].drop(path) })
	activeTarget.onInvalid = func(message string) {
		if reject := panes[selected].onInvalid; reject != nil {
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
