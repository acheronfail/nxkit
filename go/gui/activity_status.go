package gui

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"
)

func newActivityStatus(label *widget.Label) (*fyne.Container, func(message string, busy bool) bool) {
	activity := widget.NewActivity()
	indicator := container.NewCenter(activity)
	indicator.Hide()
	row := container.NewBorder(nil, nil, indicator, nil, label)
	setToolVisible(row, label.Text != "")

	set := func(message string, busy bool) bool {
		visible := message != ""
		busy = visible && busy
		changed := label.Text != message || row.Visible() != visible || indicator.Visible() != busy
		setLabel(label, message)
		if busy {
			indicator.Show()
			activity.Start()
		} else if indicator.Visible() {
			activity.Stop()
			indicator.Hide()
		}
		if changed {
			setToolVisible(row, visible)
			row.Refresh()
		}
		return changed
	}
	return row, set
}
