package gui

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

// Keep the same content across openings, including the selected transport
// and pairing address. The canvas is only available after the window opens.
type headerPopover struct {
	anchor   fyne.CanvasObject
	scroll   *container.Scroll
	popup    *widget.PopUp
	trailing bool
}

func (t *appTabs) bindPopover(p *headerPopover, button *widget.Button, anchor, body fyne.CanvasObject, trailing bool) {
	p.anchor, p.trailing = anchor, trailing
	p.scroll = container.NewVScroll(container.New(layout.NewCustomPaddedLayout(10, 10, 12, 12), body))
	button.OnTapped = func() {
		if p.visible() {
			p.hide()
			return
		}
		t.dismissPopovers()
		p.show()
	}
}

func (p *headerPopover) visible() bool { return p.popup != nil && p.popup.Visible() }

func (p *headerPopover) hide() {
	if p.visible() {
		p.popup.Hide()
	}
}

func (t *appTabs) dismissPopovers() {
	t.connectionMenu.hide()
	t.activityMenu.hide()
}

func (p *headerPopover) show() {
	if p.popup == nil {
		c := fyne.CurrentApp().Driver().CanvasForObject(p.anchor)
		if c == nil {
			return
		}
		p.popup = widget.NewPopUp(p.scroll, c)
	}
	p.popup.Show()
	p.scroll.ScrollToTop()
	p.fit()
}

func (p *headerPopover) fit() {
	if !p.visible() {
		return
	}
	size := p.popup.Canvas.Size()
	pos := fyne.CurrentApp().Driver().AbsolutePositionForObject(p.anchor)
	pos.Y += p.anchor.Size().Height + 6
	width := min(float32(440), size.Width-24)
	if p.trailing {
		pos.X += p.anchor.Size().Width - width
	}
	pos.X = max(12, min(pos.X, size.Width-width-12))
	// Measure wrapping at the final width before limiting the scroll viewport.
	content := p.scroll.Content
	content.Resize(fyne.NewSize(width-theme.InnerPadding(), content.MinSize().Height))
	height := min(content.MinSize().Height+theme.InnerPadding(), max(1, size.Height-pos.Y-12))
	p.popup.Resize(fyne.NewSize(width, height))
	p.popup.Move(pos)
}

func (t *appTabs) openConnection() {
	t.activityMenu.hide()
	t.connectionMenu.show()
}

func (t *appTabs) handleKey(key *fyne.KeyEvent) {
	if key.Name != fyne.KeyEscape {
		return
	}
	for _, p := range []*headerPopover{&t.activityMenu, &t.connectionMenu} {
		if p.visible() && p.popup.Canvas.Overlays().Top() == p.popup {
			p.hide()
			return
		}
	}
}
