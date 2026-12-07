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
	window.Resize(fyne.NewSize(960, 560))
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
	require.False(t, compactPickerVisible(), "all tabs should fit at compact desktop width")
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
