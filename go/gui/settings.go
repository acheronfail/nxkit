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
			clearKeys.Disable()
			return
		}
		if state.keysDetected {
			status.SetText("Detected automatically")
		} else {
			status.SetText("Selected manually")
		}
		path.SetText(state.KeysPath)
		path.Show()
		clearKeys.Enable()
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
	description.Wrapping = fyne.TextWrapWord
	searchLocations := newWrappingPathLabel(strings.Join(state.ProdKeysSearchPaths, "\n"))
	locations := widget.NewAccordion(widget.NewAccordionItem("Default search locations", searchLocations))
	if len(state.ProdKeysSearchPaths) == 0 {
		locations.Hide()
		reloadKeys.Disable()
	}

	advanced := widget.NewCheck("Show advanced settings", state.SetShowAdvanced)
	advanced.SetChecked(state.ShowAdvanced)
	versionLabelStyle := widget.RichTextStyle{
		ColorName: theme.ColorNamePrimary,
		SizeName:  theme.SizeNameCaptionText,
		TextStyle: fyne.TextStyle{Monospace: true},
		Inline:    true,
	}
	versionNumberStyle := versionLabelStyle
	versionNumberStyle.ColorName = theme.ColorNameError
	version := widget.NewRichText(
		&widget.TextSegment{Text: "version ", Style: versionLabelStyle},
		&widget.TextSegment{Text: packageVersion, Style: versionNumberStyle},
	)

	keysPanel := newSectionPanel(container.New(layout.NewCustomPaddedVBoxLayout(controlGap),
		newSectionHeading("Prod keys"),
		description,
		widget.NewSeparator(),
		status, path,
		container.New(layout.NewCustomPaddedHBoxLayout(controlGap), chooseKeys, reloadKeys, clearKeys),
		feedback, locations,
	))
	content = container.New(layout.NewCustomPaddedVBoxLayout(panelGap),
		keysPanel, newSectionPanel(advanced),
	)
	footer := container.NewHBox(layout.NewSpacer(), version)

	return container.NewBorder(nil, footer, nil, nil, content)
}
