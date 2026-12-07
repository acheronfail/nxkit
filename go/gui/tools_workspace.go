package gui

import (
	"fmt"
	"iter"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

const (
	toolsPickerWidth = 208
	toolsWideLayout  = 620
	toolsPaneGap     = 14
)

type toolsPickerGroup struct {
	heading string
	panes   []*fileToolPane
}

func newToolsWorkspace(groups ...toolsPickerGroup) fyne.CanvasObject {
	type toolChoice struct {
		selection    *panelBackground
		badge        *widget.Label
		activityLink *widget.Button
		filename     *widget.Label
		activityRow  *fyne.Container
		activityRule *widget.Separator
	}
	var panes []*fileToolPane
	for _, group := range groups {
		panes = append(panes, group.panes...)
	}
	picker := container.New(toolsPickerLayout{})
	pickerPanel := newSectionPanel(picker)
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
	workspace := container.New(toolsWorkspaceLayout{picker: picker}, pickerPanel, workArea)
	content := newPaddedTabContent(workspace)

	selectTool := func(index int) {
		drawer.Hide()
		if selected != index {
			choices[selected].selection.Hide()
			selected = index
			choices[selected].selection.Show()
			title.Text = panes[selected].title
			titleText.Refresh()
			description.SetText(panes[selected].description)
			detail.Objects = []fyne.CanvasObject{panes[selected].region}
		}
		panes[selected].refresh()
		scroll.ScrollToTop()
	}
	updateActivity := func() {
		count := 0
		layoutChanged := false
		for i, pane := range panes {
			choice := choices[i]
			job := pane.job
			visible := job != nil
			setToolVisible(choice.activityRule, visible && count > 0)
			if visible != choice.activityRow.Visible() {
				setToolVisible(choice.activityRow, visible)
				setToolVisible(choice.badge, visible)
				layoutChanged = true
			}
			if !visible {
				continue
			}
			count++
			state := job.activityStatus()
			badge := state
			if job.phase == toolRunning {
				badge = "Running"
			}
			if choice.badge.Text != badge {
				choice.badge.SetText(badge)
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

	targets := make([]*toolDropTarget, 0, len(panes)+1)
	addTool := func(i int, pane *fileToolPane) {
		button := widget.NewButton(pane.title, func() { selectTool(i) })
		button.Alignment = widget.ButtonAlignLeading
		button.Importance = widget.LowImportance
		selection := newPanelBackground(panelSelectionColor, theme.ColorNamePrimary)
		setToolVisible(selection, i == selected)
		badge := widget.NewLabel("")
		badge.Truncation = fyne.TextTruncateEllipsis
		badge.TextStyle.Italic = true
		badge.Hide()
		item := container.NewVBox(container.NewStack(selection, button), badge)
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
			selection: selection, badge: badge,
			activityLink: link, filename: filename, activityRow: row, activityRule: rule,
		}

		target := newToolDropTarget(item, func(path string) {
			selectTool(i)
			pane.drop(path)
		})
		target.onInvalid = func(message string) {
			selectTool(i)
			pane.onInvalid(message)
		}
		targets = append(targets, target)

		pane.onActivity = updateActivity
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
	activeTarget.onInvalid = func(message string) { panes[selected].onInvalid(message) }
	targets = append(targets, activeTarget)
	if mainWindow != nil {
		registerWindowDropHandler(windowDropHandlerTools, func(position fyne.Position, uris []fyne.URI) {
			handleToolDrop(position, uris, targets)
		})
	}
	return content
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

// toolsWorkspaceLayout keeps the picker visible while the selected form scrolls.
type toolsWorkspaceLayout struct {
	picker *fyne.Container
}

func (l toolsWorkspaceLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	panel, detail := objects[0].MinSize(), objects[1].MinSize()
	compactHeight := panel.Height + toolsPaneGap + detail.Height
	return fyne.NewSize(max(panel.Width, detail.Width), max(compactHeight, l.sidebarHeight(panel.Height)))
}

func (l toolsWorkspaceLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	panel, detail := objects[0], objects[1]
	panel.Move(fyne.NewPos(0, 0))
	panelHeight := panel.MinSize().Height
	if size.Width >= toolsWideLayout {
		panel.Resize(fyne.NewSize(toolsPickerWidth, l.sidebarHeight(panelHeight)))
		detail.Move(fyne.NewPos(toolsPickerWidth+toolsPaneGap, 0))
		detail.Resize(fyne.NewSize(size.Width-toolsPickerWidth-toolsPaneGap, size.Height))
		return
	}
	columns := toolsPickerColumns(l.picker.Objects, size.Width-2*panelInset)
	panelHeight += toolsPickerGridSize(l.picker.Objects, columns).Height - l.picker.MinSize().Height
	panel.Resize(fyne.NewSize(size.Width, panelHeight))
	detail.Move(fyne.NewPos(0, panelHeight+toolsPaneGap))
	detail.Resize(fyne.NewSize(size.Width, max(0, size.Height-panelHeight-toolsPaneGap)))
}

func (l toolsWorkspaceLayout) sidebarHeight(compactHeight float32) float32 {
	// Keep the headings and divider while allowing one row per tool.
	return compactHeight - l.picker.MinSize().Height + toolsPickerGridSize(l.picker.Objects, 1).Height
}

// The picker uses one column in the sidebar and fits each group into rows above the compact form.
type toolsPickerLayout struct{}

const toolsPickerRowGap = 6

func (toolsPickerLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	return toolsPickerGridSize(objects, 2)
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

func (toolsPickerLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	columns := toolsPickerColumns(objects, size.Width)
	gap := theme.Padding()
	y := float32(0)
	for row := range toolsPickerRows(objects, columns) {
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
	if width <= toolsPickerWidth {
		return 1
	}
	if toolsPickerGridSize(objects, 3).Width <= width {
		return 3
	}
	return 2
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
