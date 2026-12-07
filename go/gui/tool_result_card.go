package gui

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

func newToolResultCard(dismiss *widget.Button, actions ...fyne.CanvasObject) (*fyne.Container, func(fileToolPhase, string, string, string)) {
	heading := toolHeading("")
	heading.SizeName = theme.SizeNameSubHeadingText
	icon := widget.NewIcon(nil)
	iconSlot := container.NewGridWrap(fyne.NewSquareSize(20), icon)
	name := newPathLabel("")
	detail := toolText("")
	detail.Selectable = true
	border := newPanelBackground(panelSurfaceColor, theme.ColorNameSeparator)
	title := container.NewBorder(nil, nil, container.NewCenter(iconSlot), container.NewCenter(dismiss), heading)
	rows := append([]fyne.CanvasObject{title, name, detail}, actions...)
	panel := container.NewStack(border, container.New(layout.NewCustomPaddedLayout(panelInset, panelInset, panelInset, panelInset),
		container.NewVBox(rows...)))
	panel.Hide()
	return panel, func(phase fileToolPhase, title, inputName, message string) {
		colorName, iconResource := theme.ColorNameSuccess, theme.ConfirmIcon()
		switch phase {
		case toolCanceled:
			colorName, iconResource = theme.ColorNameWarning, theme.CancelIcon()
		case toolWarning:
			colorName, iconResource = theme.ColorNameWarning, theme.WarningIcon()
		case toolFailed:
			colorName, iconResource = theme.ColorNameError, theme.ErrorIcon()
		}
		border.strokeName = colorName
		border.Refresh()
		icon.SetResource(theme.NewColoredResource(iconResource, colorName))
		setLabel(heading, title)
		setLabel(name, inputName)
		setToolVisible(name, inputName != "")
		setLabel(detail, message)
		setToolVisible(detail, message != "")
		panel.Show()
		panel.Refresh()
	}
}
