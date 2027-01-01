package gui

import (
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

func SettingsTab() fyne.CanvasObject {
	return newSettingsTab(chooseNativeFile)
}

func newSettingsTab(chooseFile func(string, []nativeFileFilter, func(string))) fyne.CanvasObject {
	return settingsContent(chooseFile, nil)
}

func settingsWithCompanion(open func()) fyne.CanvasObject {
	return settingsContent(chooseNativeFile, open)
}

func settingsContent(chooseFile func(string, []nativeFileFilter, func(string)), open func()) fyne.CanvasObject {
	status := widget.NewLabelWithStyle("", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	path := newWrappingPathLabel("")
	feedback := widget.NewLabel("")
	feedback.Wrapping = fyne.TextWrapWord
	feedback.Hide()

	var content *fyne.Container
	setFeedback := func(message string) {
		feedback.SetText(message)
		if message == "" {
			feedback.Hide()
		} else {
			feedback.Show()
		}
		content.Refresh()
	}

	clearKeys := widget.NewButton("Clear keys", nil)
	clearKeys.Importance = widget.LowImportance
	refreshStatus := func() {
		if state.KeysPath == "" {
			status.SetText("No prod.keys configured")
			path.Hide()
			clearKeys.Hide()
			return
		}
		if state.keysDetected {
			status.SetText("Detected automatically")
		} else {
			status.SetText("Selected manually")
		}
		path.SetText(state.KeysPath)
		path.Show()
		clearKeys.Show()
	}

	chooseKeys := widget.NewButtonWithIcon("Choose prod.keys…", theme.FileIcon(), func() {
		chooseFile("Choose prod.keys", []nativeFileFilter{
			extensionFilter("prod.keys", ".keys"),
		}, func(path string) {
			if err := state.SetKeysPath(path); err != nil {
				setFeedback("Couldn’t load prod.keys. " + err.Error())
				return
			}
			refreshStatus()
			setFeedback("")
		})
	})
	chooseKeys.Importance = widget.HighImportance

	clearKeys.OnTapped = func() {
		state.ClearKeys()
		refreshStatus()
		setFeedback("")
	}
	reloadKeys := widget.NewButton("Search default locations", func() {
		found := state.SearchDefaultKeys()
		refreshStatus()
		switch {
		case found:
			setFeedback("")
		case state.KeysPath != "":
			setFeedback("No prod.keys found in the default locations. Your current keys are still in use.")
		default:
			setFeedback("No prod.keys found in the default locations. Choose the file to add it manually.")
		}
	})
	refreshStatus()

	description := widget.NewLabel("Used to create NSP forwarders, compress NSP packages, and read encrypted NAND partitions.")
	description.Importance = widget.LowImportance
	description.Wrapping = fyne.TextWrapWord
	searchLocations := newWrappingPathLabel(strings.Join(state.ProdKeysSearchPaths, "\n"))
	locations := widget.NewAccordion(widget.NewAccordionItem("Default search locations", searchLocations))
	if len(state.ProdKeysSearchPaths) == 0 {
		locations.Hide()
		reloadKeys.Hide()
	}

	versionLabelStyle := widget.RichTextStyle{
		ColorName: theme.ColorNamePrimary,
		SizeName:  theme.SizeNameCaptionText,
		TextStyle: fyne.TextStyle{Monospace: true},
		Inline:    true,
	}
	versionNumberStyle := versionLabelStyle
	versionNumberStyle.ColorName = sectionHeadingColor
	version := widget.NewRichText(
		&widget.TextSegment{Text: "version ", Style: versionLabelStyle},
		&widget.TextSegment{Text: packageVersion, Style: versionNumberStyle},
	)

	keysPanel := newSectionPanel(container.New(layout.NewCustomPaddedVBoxLayout(controlGap),
		newSectionHeading("prod.keys"),
		switchFieldAction(container.NewVBox(status, path), container.NewCenter(chooseKeys)), description, subtleRule(), container.NewHBox(reloadKeys, clearKeys),
		feedback, locations,
	))
	content = container.New(layout.NewCustomPaddedVBoxLayout(panelGap), keysPanel)
	if state.updates != nil && updateEnabled() {
		content.Add(state.updates.panel())
	}
	if open != nil {
		companion := container.NewVBox(newSectionHeading("Switch companion"), toolText("Connect to check the installed version and update the Switch app."))
		content.Add(newSectionPanel(switchFieldAction(companion, container.NewCenter(widget.NewButton("Connection…", open)))))
	}
	footer := container.NewHBox(layout.NewSpacer(), version)

	return container.NewBorder(nil, footer, nil, nil, content)
}
