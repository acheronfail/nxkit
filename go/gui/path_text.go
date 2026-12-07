package gui

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/widget"
)

func newPathLabel(text string) *widget.Label {
	label := widget.NewLabelWithStyle(text, fyne.TextAlignLeading, fyne.TextStyle{Monospace: true})
	label.Truncation = fyne.TextTruncateEllipsis
	label.Selectable = true
	return label
}

func newWrappingPathLabel(text string) *widget.Label {
	label := newPathLabel(text)
	label.Truncation = fyne.TextTruncateOff
	label.Wrapping = fyne.TextWrapBreak
	return label
}
