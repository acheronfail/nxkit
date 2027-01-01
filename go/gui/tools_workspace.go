package gui

import (
	"fmt"
	"slices"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/acheronfail/nxkit/lib/switchlink"
)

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

func newToolsWorkspace(live *switchTools, items []toolsPickerItem, extra ...*container.TabItem) *appTabs {
	type page struct {
		item   toolsPickerItem
		tab    *container.TabItem
		active *fileToolPane
		detail *fyne.Container
		scroll *container.Scroll
		modes  *widget.RadioGroup
	}
	pages := map[*container.TabItem]*page{}
	var all []*container.TabItem

	for _, item := range items {
		p := &page{item: item, active: item.panes[0]}
		p.detail = container.NewStack(p.active.region)
		body := container.New(layout.NewCustomPaddedVBoxLayout(12))
		if len(item.modes) > 0 {
			p.modes = widget.NewRadioGroup(item.modes, func(mode string) {
				for i, label := range item.modes {
					if label == mode && p.active != item.panes[i] {
						item.panes[i].activate()
					}
				}
			})
			p.modes.Horizontal, p.modes.Required = true, true
			p.modes.SetSelected(item.modes[0])
			body.Add(p.modes)
		}
		if item.title == "Installed titles" || item.title == "Save backups" || item.title == "SD card" {
			body.Add(live.connectionPrompt(body.Refresh))
		}

		title := widget.NewRichText(newPageTitleSegment(item.title))
		var work fyne.CanvasObject
		if p.active.viewport != nil {
			p.scroll = p.active.viewport
			work = container.NewBorder(switchFieldAction(title, container.NewCenter(p.active.action)), nil, nil, nil, p.detail)
		} else {
			body.Add(p.detail)
			p.scroll = container.NewVScroll(body)
			header := container.NewVBox(title, item.description)
			work = container.New(toolsWorkAreaLayout{}, header, p.scroll)
		}
		p.tab = container.NewTabItem(item.title, newPaddedTabContent(work))
		pages[p.tab] = p
		all = append(all, p.tab)
	}
	homebrew := slices.IndexFunc(all, func(tab *container.TabItem) bool { return tab.Text == "Inspect NRO" })
	for _, item := range extra {
		if item.Text == "NAND Explorer" && homebrew >= 0 {
			all = slices.Insert(all, homebrew, item)
		} else {
			all = append(all, item)
		}
	}
	tabs := newAppTabs(all...)
	activity := widget.NewButtonWithIcon("Activity", theme.MenuDropDownIcon(), nil)
	activity.IconPlacement = widget.ButtonIconTrailingText
	activity.Importance = widget.LowImportance
	connect := widget.NewButtonWithIcon("Connect Switch", theme.MenuDropDownIcon(), nil)
	connect.IconPlacement = widget.ButtonIconTrailingText
	connect.Importance = widget.LowImportance

	tabs.activity.Add(activity)
	empty := widget.NewLabel("No recent activity")
	rows := container.NewVBox(empty)
	tabs.bindPopover(&tabs.activityMenu, activity, tabs.activity, rows, true)
	controls := live.connection(live.deps, tabs.connectionMenu.fit)
	tabs.bindPopover(&tabs.connectionMenu, connect, tabs.connection, controls, false)
	live.showConnection = tabs.openConnection
	hardware := canvas.NewImageFromResource(switchGraphic)
	hardware.FillMode = canvas.ImageFillContain
	tabs.connection.Add(container.NewHBox(container.NewGridWrap(fyne.NewSize(56, 34), hardware), connect))
	wasConnected := false
	live.render = append(live.render, func(s switchlink.Snapshot) {
		text := "Connect Switch"
		if s.Connected {
			text = s.Transport + " connected"
		} else if s.Transport == "USB" {
			text = "Waiting for USB"
			if s.USBIssue != "" {
				text = "USB issue"
			}
		} else if s.Paired {
			text = "Reconnecting…"
		} else if s.Transport != "" {
			text = "Wi-Fi pairing…"
		}
		if s.Connected && !wasConnected {
			tabs.connectionMenu.hide()
		}
		wasConnected = s.Connected
		if text != connect.Text {
			connect.SetText(text)
			tabs.content.Refresh()
		}
	})
	type entry struct {
		pane             *fileToolPane
		status, filename *widget.Label
		row              *fyne.Container
		rule             fyne.CanvasObject
	}
	var entries []entry
	updateActivity := func() {
		ordered := make([]fyne.CanvasObject, 0, len(entries)+1)
		for _, e := range entries {
			job := e.pane.job
			if job == nil {
				continue
			}
			if job.running() {
				setToolVisible(e.rule, len(ordered) > 0)
				ordered = append(ordered, e.row)
			}
			importance := widget.MediumImportance
			switch job.phase {
			case toolComplete:
				importance = widget.SuccessImportance
			case toolWarning:
				importance = widget.WarningImportance
			case toolFailed:
				importance = widget.DangerImportance
			case toolCanceled:
				importance = widget.LowImportance
			}
			if e.status.Importance != importance {
				e.status.Importance = importance
				e.status.Refresh()
			}
			status := job.activityStatus()
			if status == "" && job.running() {
				status = "Running…"
			}
			setLabel(e.status, status)
			setLabel(e.filename, job.inputName)
			setToolVisible(e.filename, job.inputName != "")
		}
		active := len(ordered)
		for _, e := range entries {
			if job := e.pane.job; job != nil && !job.running() {
				setToolVisible(e.rule, len(ordered) > 0)
				ordered = append(ordered, e.row)
			}
		}
		if len(ordered) == 0 {
			ordered = append(ordered, empty)
		}
		if !slices.Equal(rows.Objects, ordered) {
			rows.Objects = ordered
			rows.Refresh()
		}
		for tab, p := range pages {
			running := slices.ContainsFunc(p.item.panes, func(pane *fileToolPane) bool { return pane.job.running() })
			spinner := tabs.spinners[tab]
			if running != spinner.Visible() {
				if running {
					spinner.Show()
					spinner.Start()
				} else {
					spinner.Stop()
					spinner.Hide()
				}
			}
		}
		text := "Activity"
		if active > 0 {
			text = fmt.Sprintf("Activity (%d)", active)
		}
		if activity.Text != text {
			activity.SetText(text)
			tabs.content.Refresh()
		}
		if tabs.activityMenu.visible() {
			rows.Refresh()
			tabs.activityMenu.fit()
		}
	}
	var targets []*toolDropTarget
	activeTargets := map[*container.TabItem]*toolDropTarget{}
	for _, tab := range all {
		p := pages[tab]
		if p == nil {
			continue
		}
		for i, pane := range p.item.panes {
			pane.activate = func() {
				if p.active != pane {
					p.active = pane
					p.detail.Objects = []fyne.CanvasObject{pane.region}
					if p.modes != nil {
						p.modes.SetSelected(p.item.modes[i])
					}
					p.detail.Refresh()
					p.scroll.ScrollToTop()
				}
				same := tabs.items[tabs.selected] == tab
				tabs.Select(tab)
				if same {
					pane.refresh()
					tabs.content.Refresh()
				}
			}
			link := widget.NewButtonWithIcon(pane.title, theme.NavigateNextIcon(), nil)
			link.OnTapped = func() {
				pane.activate()
				p.scroll.ScrollToTop()
			}
			link.Alignment = widget.ButtonAlignLeading
			link.Importance = widget.LowImportance
			link.IconPlacement = widget.ButtonIconTrailingText
			filename := widget.NewLabel("")
			filename.Truncation = fyne.TextTruncateEllipsis
			filename.Selectable = true
			status := toolText("")
			status.Alignment = fyne.TextAlignTrailing
			rule := subtleRule()
			heading := container.NewBorder(nil, nil, link, nil, status)
			row := container.New(layout.NewCustomPaddedVBoxLayout(0), rule, heading, filename)
			entries = append(entries, entry{pane: pane, status: status, filename: filename, row: row, rule: rule})
			pane.onActivity = updateActivity
			pane.onLayout = func() {
				if p.active == pane {
					p.tab.Content.Refresh()
				}
			}
			pane.showFeedback = func() {
				if p.active == pane {
					p.scroll.ScrollToTop()
				}
			}
		}
		target := newToolDropTarget(tabs.rows[tab], func(path string) {
			tabs.Select(tab)
			if p.item.drop != nil {
				p.item.drop(p.active, path)
			} else {
				p.active.drop(path)
			}
		})
		if p.active.onFiles != nil {
			target.onFiles = func(paths []string) { tabs.Select(tab); p.active.onFiles(paths) }
		}
		target.onInvalid = func(message string) {
			tabs.Select(tab)
			if p.active.onInvalid != nil {
				p.active.onInvalid(message)
			}
		}
		targets = append(targets, target)
		body := *target
		body.region = tab.Content
		activeTargets[tab] = &body
	}
	updateActivity()
	tabs.onChange = func(item *container.TabItem) {
		if p := pages[item]; p != nil {
			p.active.refresh()
		}
	}
	tabs.dropOnSidebar = func(pos fyne.Position, uris []fyne.URI) { handleToolDrop(pos, uris, targets) }
	if mainWindow != nil {
		registerWindowDropHandler(windowDropHandlerTools, func(pos fyne.Position, uris []fyne.URI) {
			if tabs.rail.Visible() && positionInObject(pos, tabs.scroll) {
				tabs.dropOnSidebar(pos, uris)
				return
			}
			if tabs.page.Visible() {
				handleToolDrop(pos, uris, []*toolDropTarget{activeTargets[tabs.items[tabs.selected]]})
			}
		})
	}
	return tabs
}

var switchGraphic = fyne.NewStaticResource("switch.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="116" height="56" viewBox="0 0 116 56">
  <path fill="#0ebcda" d="M19 0H14C6 0 0 6 0 14V42C0 50 6 56 14 56H19Z"/>
  <path fill="#fa4e60" d="M97 0H102C110 0 116 6 116 14V42C116 50 110 56 102 56H97Z"/>
  <path fill="#090e15" d="M19 0h78v56H19z"/><path fill="#263544" d="M24 5h68v46H24z"/><path fill="#334756" d="M24 5h44L36 51H24z"/><g fill="#14202b"><circle cx="10" cy="17" r="5"/><circle cx="106" cy="35" r="5"/><path d="M4 33h12v4H4zM8 29h4v12H8z"/><circle cx="106" cy="11" r="2.3"/><circle cx="106" cy="23" r="2.3"/><circle cx="100" cy="17" r="2.3"/><circle cx="112" cy="17" r="2.3"/></g></svg>`))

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

func (t *switchTools) connectionPrompt(refresh func()) fyne.CanvasObject {
	const defaultTitle = "Open NXKit Companion on your Switch"
	const defaultHint = "Then connect over USB or Wi-Fi."
	hardware := canvas.NewImageFromResource(switchGraphic)
	hardware.FillMode = canvas.ImageFillContain
	icon := container.New(layout.NewCustomPaddedLayout(0, 0, 4, 8), container.NewCenter(container.NewGridWrap(fyne.NewSize(76, 42), hardware)))
	connect := widget.NewButton("Connect…", func() { t.showConnection() })
	connect.Importance = widget.HighImportance
	heading := toolHeading(defaultTitle)
	hint := toolText(defaultHint)
	hint.Importance = widget.LowImportance
	labels := container.NewThemeOverride(container.NewVBox(heading, hint), rowTextTheme{theme.Current()})
	prompt := container.NewBorder(nil, nil, icon, container.NewCenter(connect), labels)
	panel := container.New(layout.NewCustomPaddedVBoxLayout(controlGap), prompt)
	var setup *fyne.Container
	if len(companionNRO) > 0 && t.deps.saveFile != nil {
		save := saveCompanionButton(t.deps)
		setup = container.NewVBox(subtleRule(), switchFieldAction(toolText("First time? Save the app to the switch folder on your SD card."), container.NewCenter(save)))
		panel.Add(setup)
	}
	offline := newSectionPanel(panel)
	t.render = append(t.render, func(s switchlink.Snapshot) {
		if offline.Visible() == s.Connected {
			setToolVisible(offline, !s.Connected)
			refresh()
		}
		if s.Connected {
			return
		}
		title, detail, action := defaultTitle, defaultHint, "Connect…"
		if s.Transport != "" {
			action = "Details…"
			switch {
			case s.USBIssue != "":
				title, detail = "USB connection issue", "Open connection details to troubleshoot."
			case s.Transport == "USB":
				title, detail = "Waiting for USB", "Connect your Switch and open NXKit Companion."
			case s.Paired:
				title, detail = "Reconnecting…", "Keep NXKit Companion open on your Switch."
			default:
				title, detail = "Pairing over Wi-Fi", "Open connection details for your pairing code."
			}
		}
		if heading.Text != title {
			setLabel(heading, title)
			setLabel(hint, detail)
			connect.SetText(action)
			if setup != nil {
				setToolVisible(setup, s.Transport == "")
			}
			refresh()
		}
	})
	return offline
}
