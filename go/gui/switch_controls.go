package gui

import (
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

const switchControlRowGap = 6

func switchControlPanel(rows ...fyne.CanvasObject) *fyne.Container {
	return newSectionPanel(container.New(layout.NewCustomPaddedVBoxLayout(switchControlRowGap), rows...))
}

func switchFooter(primary fyne.CanvasObject, secondary ...fyne.CanvasObject) *fyne.Container {
	buttons := append(secondary, layout.NewSpacer(), primary)
	return container.New(layout.NewCustomPaddedHBoxLayout(controlGap), buttons...)
}

func switchWorkflowFooter(primary *widget.Button, secondary ...fyne.CanvasObject) *fyne.Container {
	width := canvas.NewRectangle(color.Transparent)
	width.SetMinSize(fyne.NewSize(112, 1))
	return switchFooter(container.NewStack(width, primary), secondary...)
}

func switchFieldAction(field, action fyne.CanvasObject) *fyne.Container {
	gap := max(0, controlGap-theme.Padding())
	trailing := container.New(layout.NewCustomPaddedLayout(0, 0, gap, 0), action)
	return container.NewBorder(nil, nil, nil, trailing, field)
}

func switchPickerRow(button *widget.Button, selection *widget.Label) *fyne.Container {
	button.Alignment = widget.ButtonAlignLeading
	width := canvas.NewRectangle(color.Transparent)
	width.SetMinSize(fyne.NewSize(160, 1))
	gap := max(0, controlGap-theme.Padding())
	picker := container.New(layout.NewCustomPaddedLayout(0, 0, 0, gap), container.NewStack(width, button))
	return container.NewBorder(nil, nil, picker, nil, selection)
}

func newSwitchFeedback(pane *fileToolPane) (*widget.Label, func(string)) {
	label := toolText("")
	label.Importance = widget.DangerImportance
	label.Hide()
	set := func(message string) {
		if label.Text == message {
			return
		}
		setLabel(label, message)
		setToolVisible(label, message != "")
		if pane.onLayout != nil {
			pane.onLayout()
		}
	}
	return label, set
}
