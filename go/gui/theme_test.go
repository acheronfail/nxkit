package gui

import (
	"image/color"
	"math"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

func TestNXKitThemeUsesCompactSpacingAndReadableText(t *testing.T) {
	nxkit := newNXKitTheme()
	defaultTheme := theme.DefaultTheme()

	for _, name := range []string{
		string(theme.SizeNameInnerPadding),
		string(theme.SizeNamePadding),
		string(theme.SizeNameSubHeadingText),
		string(theme.SizeNameLineSpacing),
	} {
		sizeName := fyne.ThemeSizeName(name)
		if got, defaultSize := nxkit.Size(sizeName), defaultTheme.Size(sizeName); got >= defaultSize {
			t.Fatalf("%s size = %v, want less than default %v", name, got, defaultSize)
		}
	}

	if nxkit.Size(theme.SizeNameCaptionText) != 11 || nxkit.Size(theme.SizeNameText) != 14 || nxkit.Size(theme.SizeNameHeadingText) != 24 {
		t.Fatal("unexpected desktop typography")
	}
	if got, want := nxkit.Size(theme.SizeNameInlineIcon), defaultTheme.Size(theme.SizeNameInlineIcon); got != want {
		t.Fatalf("inline icon size = %v, want default %v", got, want)
	}
}

func TestNXKitListPaletteHasReadableTextInLightAndDarkVariants(t *testing.T) {
	nxkit := newNXKitTheme()

	for _, variant := range []fyne.ThemeVariant{theme.VariantLight, theme.VariantDark} {
		foreground := nxkit.Color(theme.ColorNameForeground, variant)
		for _, name := range []fyne.ThemeColorName{
			fileListSurfaceColor,
			fileListStripeColor,
			fileListHoverColor,
			fileListDragColor,
			fileListDropColor,
		} {
			if got := contrastRatio(foreground, nxkit.Color(name, variant)); got < 4.5 {
				t.Fatalf("contrast for %v on %v in variant %v = %.2f, want at least 4.5", theme.ColorNameForeground, name, variant, got)
			}
		}
	}
}

func TestNXKitPrimaryForegroundHasReadableContrast(t *testing.T) {
	nxkit := newNXKitTheme()

	for _, variant := range []fyne.ThemeVariant{theme.VariantLight, theme.VariantDark} {
		if got := contrastRatio(
			nxkit.Color(theme.ColorNamePrimary, variant),
			nxkit.Color(theme.ColorNameBackground, variant),
		); got < 4.5 {
			t.Fatalf("primary text contrast in variant %v = %.2f, want at least 4.5", variant, got)
		}
		if got := contrastRatio(
			nxkit.Color(theme.ColorNameForegroundOnPrimary, variant),
			nxkit.Color(theme.ColorNamePrimary, variant),
		); got < 4.5 {
			t.Fatalf("primary foreground contrast in variant %v = %.2f, want at least 4.5", variant, got)
		}
	}
}

func TestNXKitPanelsHaveVisibleBoundaries(t *testing.T) {
	nxkit := newNXKitTheme()
	for _, variant := range []fyne.ThemeVariant{theme.VariantLight, theme.VariantDark} {
		background := nxkit.Color(theme.ColorNameBackground, variant)
		panel := nxkit.Color(panelSurfaceColor, variant)
		selection := nxkit.Color(panelSelectionColor, variant)
		separator := nxkit.Color(theme.ColorNameSeparator, variant)
		accent := nxkit.Color(theme.ColorNamePrimary, variant)
		text := nxkit.Color(theme.ColorNameForeground, variant)
		for _, check := range []struct {
			name      string
			element   color.Color
			surface   color.Color
			threshold float64
		}{
			{"separator on background", separator, background, 3},
			{"separator on panel", separator, panel, 3},
			{"selection border on panel", accent, panel, 3},
			{"selection border on selected tool", accent, selection, 3},
			{"text on panel", text, panel, 4.5},
			{"text on selected tool", text, selection, 4.5},
			{"group heading on panel", nxkit.Color(sectionHeadingColor, variant), panel, 4.5},
			{"success status on panel", nxkit.Color(theme.ColorNameSuccess, variant), panel, 4.5},
			{"warning status on panel", nxkit.Color(theme.ColorNameWarning, variant), panel, 4.5},
			{"error status on panel", nxkit.Color(theme.ColorNameError, variant), panel, 4.5},
			{"version number on background", nxkit.Color(theme.ColorNameError, variant), background, 4.5},
			{"input border on panel", nxkit.Color(theme.ColorNameInputBorder, variant), panel, 3},
			{"input border on field", nxkit.Color(theme.ColorNameInputBorder, variant), nxkit.Color(theme.ColorNameInputBackground, variant), 3},
			{"secondary button text", text, nxkit.Color(theme.ColorNameButton, variant), 4.5},
			{"disabled button text", nxkit.Color(theme.ColorNameDisabled, variant), nxkit.Color(theme.ColorNameDisabledButton, variant), 3},
		} {
			if got := contrastRatio(check.element, check.surface); got < check.threshold {
				t.Errorf("%s contrast in variant %v = %.2f, want at least %.1f", check.name, variant, got, check.threshold)
			}
		}
	}
}

func TestNXKitThemeUsesVisibleButtonInteractionColors(t *testing.T) {
	nxkit := newNXKitTheme()

	for _, tc := range []struct {
		variant fyne.ThemeVariant
		hover   color.NRGBA
		pressed color.NRGBA
	}{
		{theme.VariantLight, switchHoverLight, switchPressedLight},
		{theme.VariantDark, switchHoverDark, switchPressedDark},
	} {
		if got := nxkit.Color(theme.ColorNameHover, tc.variant); got != tc.hover {
			t.Fatalf("hover color in variant %v = %v, want %v", tc.variant, got, tc.hover)
		}
		if got := nxkit.Color(theme.ColorNamePressed, tc.variant); got != tc.pressed {
			t.Fatalf("pressed color in variant %v = %v, want %v", tc.variant, got, tc.pressed)
		}
		if tc.pressed.A <= tc.hover.A {
			t.Fatalf("pressed alpha in variant %v = %d, want greater than hover alpha %d", tc.variant, tc.pressed.A, tc.hover.A)
		}
	}
}

func TestNXKitButtonHoverChangesEveryButtonImportance(t *testing.T) {
	app := test.NewTempApp(t)
	app.Settings().SetTheme(newNXKitTheme())

	for _, importance := range []widget.Importance{
		widget.MediumImportance,
		widget.HighImportance,
		widget.DangerImportance,
	} {
		button := widget.NewButton("Action", nil)
		button.Importance = importance
		renderer := test.TempWidgetRenderer(t, button)
		renderer.Refresh()
		background := renderer.Objects()[0].(*canvas.Rectangle)
		before := color.NRGBAModel.Convert(background.FillColor)

		button.MouseIn(nil)
		renderer.Refresh()
		after := color.NRGBAModel.Convert(background.FillColor)

		if before == after {
			t.Fatalf("hover did not change button background for importance %v", importance)
		}
	}
}

func contrastRatio(foreground color.Color, background color.Color) float64 {
	lighter := relativeLuminance(foreground)
	darker := relativeLuminance(background)
	if darker > lighter {
		lighter, darker = darker, lighter
	}
	return (lighter + 0.05) / (darker + 0.05)
}

func relativeLuminance(c color.Color) float64 {
	r16, g16, b16, _ := c.RGBA()
	r := linearized(float64(r16) / 0xffff)
	g := linearized(float64(g16) / 0xffff)
	b := linearized(float64(b16) / 0xffff)
	return 0.2126*r + 0.7152*g + 0.0722*b
}

func linearized(channel float64) float64 {
	if channel <= 0.03928 {
		return channel / 12.92
	}
	return math.Pow((channel+0.055)/1.055, 2.4)
}
