package gui

import (
	"image/color"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

const (
	panelCornerRadius = 8
	panelInset        = 12
	panelGap          = 12
	controlGap        = 8
)

type panelBackground struct {
	widget.BaseWidget
	fillName     fyne.ThemeColorName
	strokeName   fyne.ThemeColorName
	cornerRadius float32
}

func newPanelBorder() *panelBackground {
	return newPanelBackground("", theme.ColorNameSeparator)
}

func newPanelBackground(fill, stroke fyne.ThemeColorName) *panelBackground {
	border := &panelBackground{fillName: fill, strokeName: stroke, cornerRadius: panelCornerRadius}
	border.ExtendBaseWidget(border)
	return border
}

func newSectionPanel(content fyne.CanvasObject) *fyne.Container {
	return container.NewStack(
		newPanelBackground(panelSurfaceColor, fileListBorderColor),
		container.New(layout.NewCustomPaddedLayout(panelInset, panelInset, panelInset, panelInset), content),
	)
}

func newSectionHeading(text string) *widget.RichText {
	return widget.NewRichText(&widget.TextSegment{
		Text: strings.ToUpper(text),
		Style: widget.RichTextStyle{
			SizeName:  theme.SizeNameCaptionText,
			TextStyle: fyne.TextStyle{Bold: true},
			ColorName: sectionHeadingColor,
		},
	})
}

func newPageTitleSegment(text string) *widget.TextSegment {
	return &widget.TextSegment{
		Text: text,
		Style: widget.RichTextStyle{
			SizeName:  theme.SizeNameHeadingText,
			TextStyle: fyne.TextStyle{Bold: true},
			ColorName: theme.ColorNameForeground,
		},
	}
}

func (b *panelBackground) CreateRenderer() fyne.WidgetRenderer {
	border := canvas.NewRectangle(color.Transparent)
	border.CornerRadius = b.cornerRadius
	if b.strokeName != "" {
		border.StrokeWidth = 1
	}
	renderer := &panelBackgroundRenderer{panel: b, border: border}
	renderer.Refresh()
	return renderer
}

type panelBackgroundRenderer struct {
	panel  *panelBackground
	border *canvas.Rectangle
}

func (r *panelBackgroundRenderer) Layout(size fyne.Size) {
	r.border.Resize(size)
}

func (*panelBackgroundRenderer) MinSize() fyne.Size {
	return fyne.NewSize(0, 0)
}

func (r *panelBackgroundRenderer) Refresh() {
	variant := fyne.CurrentApp().Settings().ThemeVariant()
	th := r.panel.Theme()
	if r.panel.fillName != "" {
		r.border.FillColor = th.Color(r.panel.fillName, variant)
	}
	if r.panel.strokeName != "" {
		r.border.StrokeColor = th.Color(r.panel.strokeName, variant)
	}
	r.border.Refresh()
}

func (r *panelBackgroundRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{r.border}
}

func (*panelBackgroundRenderer) Destroy() {}

// Keep the drop cue separate from the picker so it can disappear after selection.
func fileDropCue(text string) fyne.CanvasObject {
	label := toolHeading(text)
	label.Alignment = fyne.TextAlignCenter
	icon := container.NewCenter(container.NewGridWrap(fyne.NewSquareSize(32), widget.NewIcon(theme.UploadIcon())))
	return container.New(layout.NewCustomPaddedLayout(12, 0, 0, 0), container.NewVBox(icon, label))
}

func filePickerButtons(buttons ...fyne.CanvasObject) fyne.CanvasObject {
	return container.New(layout.NewCustomPaddedLayout(0, 4, 0, 0), container.NewCenter(
		container.New(layout.NewCustomPaddedHBoxLayout(controlGap), buttons...)))
}
