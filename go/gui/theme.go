package gui

import (
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/theme"
)

var (
	switchNeonBlue     = color.NRGBA{R: 0x5b, G: 0xd6, B: 0xee, A: 0xff}
	switchNeonRed      = color.NRGBA{R: 0xff, G: 0x57, B: 0x5f, A: 0xff}
	switchBlueLight    = color.NRGBA{R: 0x00, G: 0x6c, B: 0x80, A: 0xff}
	switchRedLight     = color.NRGBA{R: 0xb9, G: 0x26, B: 0x38, A: 0xff}
	switchHoverLight   = color.NRGBA{R: 0x00, G: 0x00, B: 0x00, A: 0x22}
	switchPressedLight = color.NRGBA{R: 0x00, G: 0x00, B: 0x00, A: 0x44}
	switchHoverDark    = color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0x22}
	switchPressedDark  = color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0x44}
)

type nxkitTheme struct {
	fyne.Theme
}

const (
	panelSurfaceColor    fyne.ThemeColorName = "nxkitPanelSurface"
	panelSelectionColor  fyne.ThemeColorName = "nxkitPanelSelection"
	sectionHeadingColor  fyne.ThemeColorName = "nxkitSectionHeading"
	fileListSurfaceColor fyne.ThemeColorName = "nxkitFileListSurface"
	fileListBorderColor  fyne.ThemeColorName = "nxkitFileListBorder"
	fileListStripeColor  fyne.ThemeColorName = "nxkitFileListStripe"
	fileListHoverColor   fyne.ThemeColorName = "nxkitFileListHover"
	fileListDragColor    fyne.ThemeColorName = "nxkitFileListDrag"
	fileListDropColor    fyne.ThemeColorName = "nxkitFileListDrop"
)

func newNXKitTheme() fyne.Theme {
	return nxkitTheme{Theme: theme.DefaultTheme()}
}

func (t nxkitTheme) Color(name fyne.ThemeColorName, variant fyne.ThemeVariant) color.Color {
	switch name {
	case theme.ColorNameForeground:
		if variant == theme.VariantLight {
			return color.NRGBA{R: 0x17, G: 0x23, B: 0x31, A: 255}
		}
		return color.NRGBA{R: 0xee, G: 0xf3, B: 0xf8, A: 255}
	case theme.ColorNameBackground:
		if variant == theme.VariantLight {
			return color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}
		}
		return color.NRGBA{R: 0x16, G: 0x1b, B: 0x23, A: 0xff}
	case theme.ColorNamePrimary, theme.ColorNameFocus, theme.ColorNameHyperlink:
		if variant == theme.VariantLight {
			return switchBlueLight
		}
		return switchNeonBlue
	case theme.ColorNameSelection:
		return switchNeonBlue
	case theme.ColorNameHover:
		if variant == theme.VariantLight {
			return switchHoverLight
		}
		return switchHoverDark
	case theme.ColorNamePressed:
		if variant == theme.VariantLight {
			return switchPressedLight
		}
		return switchPressedDark
	case theme.ColorNameForegroundOnPrimary, theme.ColorNameForegroundOnError:
		if variant == theme.VariantLight {
			return color.White
		}
		return color.Black
	case theme.ColorNameError:
		if variant == theme.VariantLight {
			return switchRedLight
		}
		return switchNeonRed
	case theme.ColorNameSuccess:
		if variant == theme.VariantLight {
			return color.NRGBA{R: 0x1a, G: 0x6d, B: 0x3b, A: 0xff}
		}
		return color.NRGBA{R: 0x75, G: 0xc8, B: 0x96, A: 0xff}
	case theme.ColorNameWarning:
		if variant == theme.VariantLight {
			return color.NRGBA{R: 0x8d, G: 0x52, B: 0x00, A: 0xff}
		}
		return color.NRGBA{R: 0xf4, G: 0xbb, B: 0x63, A: 0xff}
	case theme.ColorNameSeparator, theme.ColorNameInputBorder:
		if variant == theme.VariantLight {
			return color.NRGBA{R: 0x77, G: 0x87, B: 0x95, A: 0xff}
		}
		return color.NRGBA{R: 0x66, G: 0x79, B: 0x84, A: 0xff}
	case theme.ColorNameButton:
		if variant == theme.VariantLight {
			return color.NRGBA{R: 0xe4, G: 0xeb, B: 0xf0, A: 0xff}
		}
		return color.NRGBA{R: 0x34, G: 0x3e, B: 0x46, A: 0xff}
	case theme.ColorNameDisabled:
		if variant == theme.VariantLight {
			return color.NRGBA{R: 0x77, G: 0x7d, B: 0x83, A: 0xff}
		}
		return color.NRGBA{R: 0x81, G: 0x8b, B: 0x94, A: 0xff}
	case panelSurfaceColor, theme.ColorNameHeaderBackground, theme.ColorNameMenuBackground, theme.ColorNameOverlayBackground:
		if variant == theme.VariantLight {
			return color.NRGBA{R: 0xf4, G: 0xf6, B: 0xf8, A: 0xff}
		}
		return color.NRGBA{R: 0x10, G: 0x15, B: 0x1c, A: 0xff}
	case panelSelectionColor:
		if variant == theme.VariantLight {
			return color.NRGBA{R: 0xd9, G: 0xf3, B: 0xfa, A: 0xff}
		}
		return color.NRGBA{R: 0x16, G: 0x39, B: 0x46, A: 0xff}
	case sectionHeadingColor:
		if variant == theme.VariantLight {
			return color.NRGBA{R: 0x5e, G: 0x6e, B: 0x79, A: 0xff}
		}
		return color.NRGBA{R: 0x9e, G: 0xae, B: 0xb9, A: 0xff}
	case fileListSurfaceColor:
		if variant == theme.VariantLight {
			return color.White
		}
		return color.NRGBA{R: 0x1a, G: 0x20, B: 0x25, A: 0xff}
	case fileListBorderColor:
		if variant == theme.VariantLight {
			return color.NRGBA{R: 0xcb, G: 0xd5, B: 0xe1, A: 0xff}
		}
		return color.NRGBA{R: 0x46, G: 0x52, B: 0x5d, A: 0xff}
	case fileListStripeColor:
		if variant == theme.VariantLight {
			return color.NRGBA{R: 0xf1, G: 0xf5, B: 0xf9, A: 0xff}
		}
		return color.NRGBA{R: 0x24, G: 0x2b, B: 0x32, A: 0xff}
	case fileListHoverColor:
		if variant == theme.VariantLight {
			return color.NRGBA{R: 0xe9, G: 0xf1, B: 0xf5, A: 0xff}
		}
		return color.NRGBA{R: 0x2e, G: 0x3b, B: 0x45, A: 0xff}
	case fileListDragColor:
		if variant == theme.VariantLight {
			return color.NRGBA{R: 0xdb, G: 0xea, B: 0xfe, A: 0xff}
		}
		return color.NRGBA{R: 0x24, G: 0x2d, B: 0x36, A: 0xff}
	case fileListDropColor:
		if variant == theme.VariantLight {
			return color.NRGBA{R: 0xcc, G: 0xfb, B: 0xf1, A: 0xff}
		}
		return color.NRGBA{R: 0x1f, G: 0x36, B: 0x2d, A: 0xff}
	default:
		return t.Theme.Color(name, variant)
	}
}

func nxkitCurrentThemeVariant() fyne.ThemeVariant {
	if app := fyne.CurrentApp(); app != nil {
		return app.Settings().ThemeVariant()
	}
	return theme.VariantLight
}

func nxkitThemeColor(name fyne.ThemeColorName) color.Color {
	variant := nxkitCurrentThemeVariant()
	if app := fyne.CurrentApp(); app != nil {
		return app.Settings().Theme().Color(name, variant)
	}
	return newNXKitTheme().Color(name, variant)
}

func (t nxkitTheme) Size(name fyne.ThemeSizeName) float32 {
	switch name {
	case theme.SizeNameInnerPadding:
		return 6
	case theme.SizeNamePadding:
		return 3
	case theme.SizeNameText:
		return 14
	case theme.SizeNameHeadingText:
		return 24
	case theme.SizeNameSubHeadingText:
		return 17
	case theme.SizeNameCaptionText:
		return 11
	case theme.SizeNameInputRadius, theme.SizeNameSelectionRadius:
		return 6
	case theme.SizeNameLineSpacing:
		return 3
	default:
		return t.Theme.Size(name)
	}
}

// Keep a row’s title and subtitle close without shrinking its controls.
type rowTextTheme struct{ fyne.Theme }

func (t rowTextTheme) Size(name fyne.ThemeSizeName) float32 {
	if name == theme.SizeNameInnerPadding {
		return 2
	}
	return t.Theme.Size(name)
}

func (t rowTextTheme) Color(name fyne.ThemeColorName, v fyne.ThemeVariant) color.Color {
	if name == theme.ColorNameDisabled {
		return t.Theme.Color(sectionHeadingColor, v)
	}
	return t.Theme.Color(name, v)
}
