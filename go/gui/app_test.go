package gui

import (
	"image/color"
	"os"
	"path/filepath"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
	"github.com/stretchr/testify/require"
)

func TestScrollableTabItemsDoNotSetTallMinimumHeight(t *testing.T) {
	test.NewTempApp(t)

	tallContent := canvas.NewRectangle(color.Black)
	tallContent.SetMinSize(fyne.NewSize(300, 1000))
	otherTallContent := canvas.NewRectangle(color.Black)
	otherTallContent.SetMinSize(fyne.NewSize(300, 1000))

	tabs := newAppTabs(
		newScrollableTabItem("Tall A", tallContent),
		newScrollableTabItem("Tall B", otherTallContent),
	)

	if got, wantLessThan := tabs.content.MinSize().Height, tallContent.MinSize().Height; got >= wantLessThan {
		t.Fatalf("tab minimum height = %v, want less than tall content height %v", got, wantLessThan)
	}
}

func TestAppTabsSwitchPagesAndKeepNavigationAvailableAtNarrowWidths(t *testing.T) {
	useTabTestApp(t)
	payload := container.NewTabItem("Payload Injector", widget.NewLabel("Payload page"))
	forwarder := container.NewTabItem("NRO Forwarder", widget.NewLabel("Forwarder page"))
	nand := container.NewTabItem("NAND Explorer", widget.NewLabel("NAND page"))
	tools := container.NewTabItem("Tools", widget.NewLabel("Tools page"))
	settings := container.NewTabItem("Settings", widget.NewLabel("Settings page"))
	tabs := newAppTabs(payload, forwarder, nand, tools, settings)
	window := test.NewTempWindow(t, tabs.content)
	window.Resize(fyne.NewSize(960, 720))
	var changes []string
	tabs.OnUnselected = func(item *container.TabItem) { changes = append(changes, "-"+item.Text) }
	tabs.OnSelected = func(item *container.TabItem) { changes = append(changes, "+"+item.Text) }

	button := findVisibleButtonByText(t, tabs.content, "Tools")
	location := fyne.CurrentApp().Driver().AbsolutePositionForObject(button)
	test.TapCanvas(window.Canvas(), location.Add(fyne.NewPos(button.Size().Width/2, button.Size().Height/2)))
	require.Equal(t, []string{"-Payload Injector", "+Tools"}, changes)
	requireTabLabel(t, tabs.content, "Tools page")
	require.False(t, payload.Content.Visible(), "inactive page should be hidden")
	require.True(t, tabs.highlights[3].Visible())

	compactPickerVisible := func() bool {
		var visible bool
		visitTabWidgets(tabs.content, func(o fyne.CanvasObject) { visible = visible || o == tabs.picker })
		return visible
	}
	window.Resize(fyne.NewSize(480, 540))
	require.True(t, compactPickerVisible())
	window.Resize(fyne.NewSize(360, 540))
	require.True(t, compactPickerVisible())
	require.Equal(t, "Tools", tabs.picker.Selected)
	tabs.picker.SetSelected("Settings")
	requireTabLabel(t, tabs.content, "Settings page")

	tabs.Select(forwarder)
	requireTabLabel(t, tabs.content, "Forwarder page")
	require.Equal(t, "NRO Forwarder", tabs.picker.Selected)
	require.Equal(t, []string{"-Payload Injector", "+Tools", "-Tools", "+Settings", "-Settings", "+NRO Forwarder"}, changes)
}

func TestAppTabsRememberSelection(t *testing.T) {
	preferences := test.NewTempApp(t).Preferences()
	payload := func() *container.TabItem {
		return container.NewTabItem("Payload Injector", widget.NewLabel("Payload page"))
	}
	settings := func() *container.TabItem {
		return container.NewTabItem("Settings", widget.NewLabel("Settings page"))
	}
	var selected []string
	onSelected := func(item *container.TabItem) { selected = append(selected, item.Text) }

	preferences.SetString(lastTabPreference, "Removed tab")
	tabs := newAppTabs(payload(), settings())
	tabs.rememberSelection(preferences, onSelected)
	require.Equal(t, "Payload Injector", tabs.picker.Selected)
	tabs.SelectIndex(1)
	require.Equal(t, "Settings", preferences.String(lastTabPreference))

	tabs = newAppTabs(payload(), container.NewTabItem("Tools", widget.NewLabel("Tools page")), settings())
	tabs.rememberSelection(preferences, onSelected)
	requireTabLabel(t, tabs.content, "Settings page")
	require.Equal(t, "Settings", tabs.picker.Selected)
	require.Equal(t, []string{"Payload Injector", "Settings", "Settings"}, selected)
}

func TestAppStateRestoresSelectedKeys(t *testing.T) {
	preferences := test.NewTempApp(t).Preferences()
	dir := t.TempDir()
	manual := filepath.Join(dir, "manual.keys")
	detected := filepath.Join(dir, "prod.keys")
	writeTabTestFile(t, manual, forwarderTestKeys)
	writeTabTestFile(t, detected, forwarderTestKeys)
	newState := func() *appState {
		return &appState{preferences: preferences, ProdKeysSearchPaths: []string{detected}}
	}

	current := newState()
	require.NoError(t, current.SetKeysPath(manual))
	require.Error(t, current.SetKeysPath(filepath.Join(dir, "missing.keys")))
	current = newState()
	current.restoreKeys()
	require.Equal(t, manual, current.KeysPath)
	require.NotNil(t, current.Keys)
	require.False(t, current.keysDetected)

	require.NoError(t, os.Remove(manual))
	current = newState()
	current.restoreKeys()
	require.Equal(t, detected, current.KeysPath)
	require.True(t, current.keysDetected)

	writeTabTestFile(t, manual, forwarderTestKeys)
	require.NoError(t, current.SetKeysPath(manual))
	current.ClearKeys()
	current = newState()
	current.restoreKeys()
	require.Equal(t, detected, current.KeysPath)
	require.True(t, current.keysDetected)

	require.NoError(t, current.SetKeysPath(manual))
	require.True(t, current.SearchDefaultKeys())
	current = newState()
	current.restoreKeys()
	require.Equal(t, detected, current.KeysPath)
	require.True(t, current.keysDetected)
}

func TestSidebarKeyboardAndCompactConnection(t *testing.T) {
	useTabTestApp(t)
	view := newToolsTab(inactiveToolsTabDependencies(t))
	defer view.close()
	tabs := view.tabs
	window := test.NewTempWindow(t, view.content)
	window.SetPadded(false)
	window.Resize(fyne.NewSize(960, 720))
	require.True(t, tabs.rail.Visible())
	require.False(t, tabs.picker.Visible())
	require.LessOrEqual(t, tabs.scroll.Content.MinSize().Height, tabs.scroll.Size().Height)
	install := findVisibleButtonByText(t, view.content, "Install titles")
	window.Canvas().Focus(install)
	require.Equal(t, install, window.Canvas().Focused())
	install.TypedKey(&fyne.KeyEvent{Name: fyne.KeySpace})
	require.Equal(t, "Install titles", tabs.picker.Selected)
	requireTabLabel(t, view.content, "Drop files here")
	test.Tap(findVisibleButtonByText(t, view.content, "Connect Switch"))
	popup := window.Canvas().Overlays().Top().(*widget.PopUp)
	require.True(t, tabs.page.Visible())
	require.True(t, tabs.highlights[tabs.selected].Visible())
	require.Equal(t, 1, visibleButtonCountByText(popup.Content, "Connect USB"))
	require.Zero(t, visibleButtonCountByText(popup.Content, "Back to Install titles"))
	var mode *widget.RadioGroup
	visitTabWidgets(popup.Content, func(o fyne.CanvasObject) {
		if r, ok := o.(*widget.RadioGroup); ok {
			mode = r
		}
	})
	require.NotNil(t, mode)
	usbHeight := popup.Content.Size().Height
	mode.SetSelected("Wi-Fi")
	require.GreaterOrEqual(t, popup.Content.Size().Height, usbHeight)
	require.NotNil(t, findVisibleButtonByText(t, popup.Content, "Start Wi-Fi pairing"))
	window.Resize(fyne.NewSize(640, 540))
	require.False(t, tabs.rail.Visible())
	require.True(t, tabs.picker.Visible())
	require.Equal(t, "Install titles", tabs.picker.Selected)
	require.LessOrEqual(t, popup.Content.Position().X+popup.Content.Size().Width, window.Canvas().Size().Width)
	test.TapCanvas(window.Canvas(), fyne.NewPos(10, 490))
	require.Nil(t, window.Canvas().Overlays().Top())
	requireTabLabel(t, view.content, "Drop files here")
	tabs.picker.SetSelected("Save backups")
	test.Tap(findVisibleButtonByText(t, view.content, "Connect…"))
	require.Same(t, popup, window.Canvas().Overlays().Top())
	tabs.picker.SetSelected("Inspect NRO")
	require.Nil(t, window.Canvas().Overlays().Top())
	require.True(t, tabs.page.Visible())
	require.False(t, tabs.connectionMenu.visible())
	require.NotNil(t, findVisibleButtonByText(t, view.content, "Choose NRO…"))
}

func TestActivityPopoverStaysOnToolAndDismisses(t *testing.T) {
	useTabTestApp(t)
	live, _, _, _ := newSwitchTools(defaultToolsTabDependencies())
	deps := inactiveToolsTabDependencies(t)
	split := newSplitAndRejoinTool(deps)
	convert := newPackageConversionTool(deps)
	tabs := newToolsWorkspace(live, []toolsPickerItem{split, convert})
	w := test.NewTempWindow(t, tabs.content)
	w.Resize(fyne.NewSize(640, 410))
	trigger := findVisibleButtonByText(t, tabs.content, "Activity")
	test.Tap(trigger)
	requireTabLabel(t, tabs.activityMenu.popup.Content, "No recent activity")
	require.True(t, tabs.page.Visible())
	require.True(t, tabs.highlights[0].Visible())
	first, second := split.panes[0], split.panes[1]
	first.job = &fileToolJob{phase: toolRunning}
	second.job = &fileToolJob{phase: toolRunning}
	first.onActivity()
	require.Equal(t, "Activity (2)", trigger.Text)
	rows := tabs.activityMenu.scroll.Content
	rowY := func(title string) float32 {
		return fyne.CurrentApp().Driver().AbsolutePositionForObject(findVisibleButtonByText(t, rows, title)).Y
	}
	require.Less(t, rowY(first.title), rowY(second.title))
	first.job.phase = toolComplete
	first.onActivity()
	require.Equal(t, "Activity (1)", trigger.Text)
	require.Less(t, rowY(second.title), rowY(first.title))
	requireTabLabel(t, rows, "Complete")
	second.job.phase = toolCanceling
	second.onActivity()
	require.Equal(t, "Activity (1)", trigger.Text)
	second.job.phase = toolCanceled
	second.onActivity()
	require.Equal(t, "Activity", trigger.Text)
	requireTabLabel(t, rows, "Canceled")

	for _, pane := range append(convert.panes, split.panes...) {
		pane.job = &fileToolJob{phase: toolRunning, inputName: "A long package filename that should not push the status outside the popover.nsp", progress: "Starting…"}
		pane.onActivity()
	}
	menu := tabs.activityMenu
	require.True(t, menu.visible())
	require.LessOrEqual(t, menu.scroll.Position().Y+menu.scroll.Size().Height, w.Canvas().Size().Height)
	require.LessOrEqual(t, menu.scroll.Position().X+menu.scroll.Size().Width, w.Canvas().Size().Width)
	require.Greater(t, menu.scroll.Content.MinSize().Height, menu.scroll.Size().Height)
	menu.scroll.ScrollToBottom()
	convert.panes[0].job.progress = "42%"
	convert.panes[0].onActivity()
	require.Greater(t, menu.scroll.Offset.Y, float32(0))
	tabs.handleKey(&fyne.KeyEvent{Name: fyne.KeyEscape})
	require.Nil(t, w.Canvas().Overlays().Top())
	test.Tap(trigger)
	test.TapCanvas(w.Canvas(), fyne.NewPos(6, 90))
	require.Nil(t, w.Canvas().Overlays().Top())
	test.Tap(trigger)
	tabs.openConnection()
	require.False(t, menu.visible())
	require.True(t, tabs.connectionMenu.visible())
	tabs.handleKey(&fyne.KeyEvent{Name: fyne.KeyEscape})
	require.Nil(t, w.Canvas().Overlays().Top())
	for _, pane := range append(convert.panes, split.panes...) {
		pane.job = nil
		pane.onActivity()
	}
}
