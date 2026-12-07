package gui

import (
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/widget"
)

const (
	fileRowHeight = 38
	fileRowRadius = 4
)

func newFileList(rows fyne.CanvasObject) (*container.Scroll, *fyne.Container) {
	scroll := container.NewVScroll(container.New(layout.NewCustomPaddedLayout(0, 0, 1, 3), rows))
	frame := container.NewStack(
		newPanelBackground(fileListSurfaceColor, fileListBorderColor),
		container.New(layout.NewCustomPaddedLayout(3, 3, 4, 6), scroll),
	)
	return scroll, frame
}

func newFileRowContent(filename string, icon fyne.Resource, trailing fyne.CanvasObject) fyne.CanvasObject {
	name := newPathLabel(filename)
	name.Selectable = false
	if trailing != nil {
		trailing = container.NewCenter(trailing)
	}
	leading := container.New(layout.NewCustomPaddedLayout(0, 0, 0, 3), container.NewCenter(widget.NewIcon(icon)))
	row := container.NewBorder(nil, nil, leading, trailing, name)
	rowInset := container.New(layout.NewCustomPaddedLayout(4, 4, 10, 10), row)
	height := canvas.NewRectangle(color.Transparent)
	height.SetMinSize(fyne.NewSize(0, fileRowHeight))
	return container.NewStack(height, rowInset)
}
