package gui

import (
	"fmt"

	"github.com/acheronfail/nxkit/lib/updater"
	"github.com/acheronfail/nxkit/resources"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/widget"
)

const tabContentPadding = 20

var (
	nxkitApp   fyne.App
	mainWindow fyne.Window
	state      *appState
)

func StartGuiApp(options Options) {
	nxkitApp = app.NewWithID("fail.acheron.nxkit")
	preferences := nxkitApp.Preferences()
	var err error
	state, err = newAppState(options, preferences)
	if err != nil {
		panic(err)
	}

	nxkitApp.SetIcon(resources.NXKitIcon)
	nxkitApp.Settings().SetTheme(newNXKitTheme())
	mainWindow = nxkitApp.NewWindow("NXKit")
	mainWindow.SetIcon(resources.NXKitIcon)
	mainWindow.SetPadded(false)
	mainWindow.Resize(fyne.NewSize(960, 720))

	updates := &updateControls{preferences: preferences}
	state.updates = updates
	shortcutQuit := &desktop.CustomShortcut{KeyName: fyne.KeyQ, Modifier: fyne.KeyModifierControl}
	mainWindow.Canvas().AddShortcut(shortcutQuit, func(shortcut fyne.Shortcut) {
		if !updates.installing {
			nxkitApp.Quit()
		}
	})

	payloadInjector := newPayloadInjectorTab()
	payloadInjectorItem := newScrollableTabItem("Payload Injector", payloadInjector.content)
	nandExplorerItem := container.NewTabItem("NAND Explorer", newPaddedTabContent(NandExplorerTab()))
	var tabs *appTabs
	settingsItem := newScrollableTabItem("Settings", settingsWithCompanion(func() { tabs.openConnection() }))
	openSettings := func() { tabs.Select(settingsItem) }
	forwarderDeps := defaultForwarderDependencies()
	forwarderDeps.openSettings = openSettings
	forwarder := newForwarderTab(forwarderDeps)
	forwarderItem := newScrollableTabItem("NRO Forwarder", forwarder.content)
	toolsDeps := defaultToolsTabDependencies()
	toolsDeps.openSettings = openSettings
	toolsDeps.useInForwarder = func(info nroInspection) bool {
		if !forwarder.useNRO(info) {
			return false
		}
		tabs.Select(forwarderItem)
		return true
	}
	toolsView := newToolsTab(toolsDeps, nandExplorerItem, forwarderItem, payloadInjectorItem, settingsItem)
	tabs = toolsView.tabs
	if preferences.String(lastTabPreference) == "" {
		tabs.Select(payloadInjectorItem)
	}
	mainWindow.Canvas().SetOnTypedKey(tabs.handleKey)
	onTabSelected := func(item *container.TabItem) {
		switch item {
		case nandExplorerItem:
			setActiveWindowDropHandler(windowDropHandlerNAND)
		default:
			setActiveWindowDropHandler(windowDropHandlerTools)
			toolsView.refreshKeys()
		}
		if item == forwarderItem {
			forwarder.refreshKeys()
		}
		if item == payloadInjectorItem {
			payloadInjector.startWatching()
		}
	}
	tabs.OnUnselected = func(item *container.TabItem) {
		if item == payloadInjectorItem {
			payloadInjector.stopWatching()
			payloadInjector.setConnectionStatus(payloadCheckingStatus, false)
		}
	}
	nxkitApp.Lifecycle().SetOnStopped(func() {
		payloadInjector.stopWatching()
		toolsView.close()
	})

	for i := 1; i <= min(9, len(tabs.items)); i++ {
		index := i - 1
		key := fyne.KeyName(fmt.Sprintf("%d", i))
		mainWindow.Canvas().AddShortcut(&desktop.CustomShortcut{KeyName: key, Modifier: fyne.KeyModifierControl}, func(fyne.Shortcut) {
			tabs.SelectIndex(index)
		})
		mainWindow.Canvas().AddShortcut(&desktop.CustomShortcut{KeyName: key, Modifier: fyne.KeyModifierSuper}, func(fyne.Shortcut) {
			tabs.SelectIndex(index)
		})
	}

	mainWindow.SetContent(tabs.content)
	mainWindow.SetOnDropped(func(pos fyne.Position, uris []fyne.URI) {
		if tabs.rail.Visible() && positionInObject(pos, tabs.scroll) {
			tabs.dropOnSidebar(pos, uris)
		} else if tabs.page.Visible() {
			dispatchWindowDrop(pos, uris)
		}
	})
	tabs.rememberSelection(preferences, onTabSelected)

	updates.busy = func() bool { return activeTasks.Load() != 0 || toolsView.switchBusy() }
	nxkitApp.Lifecycle().SetOnStarted(func() {
		if options.Updated || options.UpdateFailed {
			updater.Started(options.Updated)
		}
		if options.UpdateFailed {
			updateError(fmt.Errorf("NXKit couldn’t start the new version. Your previous version was restored."), updater.Releases+"/latest")
		} else if !options.Updated {
			updates.lookup(true)
		}
	})
	mainWindow.Show()
	if options.Updated && !updateWindowReady(mainWindow) {
		// Exiting without acknowledgement tells the helper to roll back.
		return
	}
	nxkitApp.Run()
	if updates.apply != nil {
		updates.apply()
	}
}

func newScrollableTabItem(text string, content fyne.CanvasObject) *container.TabItem {
	return container.NewTabItem(text, newPaddedTabContent(container.NewBorder(widget.NewRichText(newPageTitleSegment(text)), nil, nil, nil, container.NewVScroll(content))))
}

func newPaddedTabContent(content fyne.CanvasObject) fyne.CanvasObject {
	return container.New(
		layout.NewCustomPaddedLayout(tabContentPadding, tabContentPadding, tabContentPadding, tabContentPadding),
		content,
	)
}
