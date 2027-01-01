package gui

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/acheronfail/nxkit/lib/hacbrewpack"
)

func TestSettingsKeySelectionAndDefaultSearch(t *testing.T) {
	useTabTestApp(t)
	dir := t.TempDir()
	manual := filepath.Join(dir, "manual.keys")
	detected := filepath.Join(dir, "prod.keys")
	writeTabTestFile(t, manual, forwarderTestKeys)
	writeTabTestFile(t, detected, nil)
	state.ProdKeysSearchPaths = []string{detected}

	tab := newSettingsTab(func(_ string, _ []nativeFileFilter, picked func(string)) { picked(manual) })
	var version *widget.RichText
	visitTabWidgets(tab, func(o fyne.CanvasObject) {
		if text, ok := o.(*widget.RichText); ok && text.String() == "version "+packageVersion {
			version = text
		}
	})
	if version == nil || len(version.Segments) != 2 {
		t.Fatal("Settings should show the two-part version label")
	}
	for i, name := range []fyne.ThemeColorName{theme.ColorNamePrimary, sectionHeadingColor} {
		segment, ok := version.Segments[i].(*widget.TextSegment)
		if !ok || segment.Style.ColorName != name || !segment.Style.TextStyle.Monospace {
			t.Fatalf("version segment %d should use monospace and %s", i, name)
		}
	}
	test.Tap(findButtonByText(t, tab, "Choose prod.keys…"))
	manualKeys := state.Keys
	if manualKeys == nil || state.KeysPath != manual {
		t.Fatal("manual selection did not configure keys")
	}
	requireTabLabel(t, tab, "Selected manually")
	visitTabWidgets(tab, func(object fyne.CanvasObject) {
		if label, ok := object.(*widget.Label); ok && label.Text == manual && (!label.TextStyle.Monospace || !label.Selectable || label.Wrapping != fyne.TextWrapBreak) {
			t.Fatal("selected path should be selectable, monospaced, and able to wrap")
		}
		if accordion, ok := object.(*widget.Accordion); ok {
			label, ok := accordion.Items[0].Detail.(*widget.Label)
			if !ok || label.Text != detected || !label.TextStyle.Monospace || !label.Selectable || label.Wrapping != fyne.TextWrapBreak {
				t.Fatal("default paths should be selectable, monospaced, and able to wrap")
			}
		}
	})
	requireTabLabel(t, tab, manual)

	search := findButtonByText(t, tab, "Search default locations")
	test.Tap(search)
	if state.Keys != manualKeys || state.KeysPath != manual {
		t.Fatal("a failed default search replaced the selected keys")
	}
	requireTabLabel(t, tab, "No prod.keys found in the default locations. Your current keys are still in use.")

	writeTabTestFile(t, detected, forwarderTestKeys)
	test.Tap(search)
	if state.KeysPath != detected {
		t.Fatalf("detected path = %q, want %q", state.KeysPath, detected)
	}
	requireTabLabel(t, tab, "Detected automatically")

	test.Tap(findButtonByText(t, tab, "Clear keys"))
	if state.Keys != nil || state.KeysPath != "" {
		t.Fatal("clear left keys configured")
	}
	requireTabLabel(t, tab, "No prod.keys configured")
}

func TestPayloadInjectorEmptyStateAndUSBStatus(t *testing.T) {
	useTabTestApp(t)
	state.PayloadDirectory = t.TempDir()
	var choices int
	tab := newPayloadInjectorView(func(string, []nativeFileFilter, func(string)) { choices++ })
	add := findVisibleButtonByText(t, tab.content, "Add payload…")
	test.Tap(add)
	if choices != 1 {
		t.Fatal("Add payload did not open the file picker")
	}
	for _, source := range payloadSources {
		requireTabLabel(t, tab.content, source.name)
	}
	findVisibleButtonByText(t, tab.content, "Check versions")
	findVisibleButtonByText(t, tab.content, "Download")
	findVisibleButtonByText(t, tab.content, "Open post")

	for _, status := range []string{
		payloadConnectionText(false, nil),
		payloadConnectionText(true, nil),
		payloadConnectionText(false, errors.New("USB unavailable")),
	} {
		tab.setConnectionStatus(status, false)
		requireTabLabel(t, tab.content, status)
	}
	source := filepath.Join(t.TempDir(), "sample.BIN")
	writeTabTestFile(t, source, []byte("test fixture"))
	if err := copyPayloadFile(source, state.PayloadDirectory); err != nil {
		t.Fatal(err)
	}
	if err := copyPayloadFile(source, state.PayloadDirectory); err != nil {
		t.Fatal(err)
	}
	tab.reload()
	if add != findVisibleButtonByText(t, tab.content, "Add payload…") {
		t.Fatal("Add payload button changed after populating the list")
	}
	if got := visibleButtonCountByText(tab.content, "Inject"); got != 2 {
		t.Fatalf("visible Inject buttons = %d, want 2", got)
	}
	paths, err := getPayloads()
	if err != nil || len(paths) != 2 {
		t.Fatalf("payload paths = %v, error = %v", paths, err)
	}
}

func TestForwarderValidatesBeforeSavingAndBuildsFromLocalIcon(t *testing.T) {
	useTabTestApp(t)
	keysPath := filepath.Join(t.TempDir(), "prod.keys")
	writeTabTestFile(t, keysPath, []byte("header_key = 00\n"))
	if err := state.SetKeysPath(keysPath); err != nil {
		t.Fatal(err)
	}

	var encoded bytes.Buffer
	if err := png.Encode(&encoded, image.NewNRGBA(image.Rect(0, 0, 256, 256))); err != nil {
		t.Fatal(err)
	}
	source := writeTestNRO(t, encoded.Bytes())
	out := filepath.Join(t.TempDir(), "Example.nsp")
	saves := 0
	settingsOpens := 0
	cancelSave := true
	var built hacbrewpack.Options
	var revealed string
	updates := make(chan func(), 1)
	tab := newForwarderTab(forwarderTabDependencies{
		chooseFile: func(_ string, _ []nativeFileFilter, picked func(string)) { picked(source) },
		saveFile: func(_ string, name string, _ []nativeFileFilter, done func(string, error)) {
			saves++
			if name != "Example.nsp" {
				t.Errorf("suggested filename = %q", name)
			}
			if cancelSave {
				done("", nil)
			} else {
				done(out, nil)
			}
		},
		openSettings: func() { settingsOpens++ },
		build: func(opt hacbrewpack.Options) error {
			built = opt
			return hacbrewpack.BuildForwarderNSP(opt)
		},
		updateUI: func(update func()) { updates <- update },
		reveal: func(path string) error {
			revealed = path
			return nil
		},
	})

	generate := findButtonByText(t, tab.content, "Generate NSP…")
	test.Tap(generate)
	requireTabLabel(t, tab.content, "Choose a prod.keys file that supports NSP forwarders.")
	test.Tap(findVisibleButtonByText(t, tab.content, "Open Settings"))
	if settingsOpens != 1 {
		t.Fatal("keys help did not open Settings")
	}

	writeTabTestFile(t, keysPath, forwarderTestKeys)
	if err := state.SetKeysPath(keysPath); err != nil {
		t.Fatal(err)
	}
	tab.refreshKeys()
	test.Tap(generate)
	requireTabLabel(t, tab.content, "Enter an app title.")

	findTabEntry(t, tab.content, "NX Shell").SetText("Example")
	findTabEntry(t, tab.content, "joel16").SetText("Publisher")
	findTabEntry(t, tab.content, "/switch/NX-Shell.nro").SetText(`C:\apps\game.nro`)
	test.Tap(generate)
	requireTabLabel(t, tab.content, "Enter the path to an .nro file on the Switch SD card.")

	test.Tap(findButtonByText(t, tab.content, "RetroArch ROM"))
	findTabEntry(t, tab.content, "/retroarch/cores/core_libretro_libnx.nro").SetText("sdmc:/retroarch/cores/game.nro")
	test.Tap(generate)
	requireTabLabel(t, tab.content, "Enter the path to the ROM on the Switch SD card.")
	findTabEntry(t, tab.content, "/roms/nes/game.zip").SetText("roms/nes/game.zip")
	test.Tap(generate)
	requireTabLabel(t, tab.content, "Choose a home menu icon.")
	if saves != 0 {
		t.Fatalf("invalid form opened the save dialog %d times", saves)
	}
	test.Tap(findButtonByText(t, tab.content, "Choose icon…"))
	requireTabLabel(t, tab.content, filepath.Base(source))

	test.Tap(generate)
	if saves != 1 || generate.Disabled() {
		t.Fatal("canceling save did not return to the form")
	}

	cancelSave = false
	test.Tap(generate)
	applyUIUpdate(t, updates)
	requireTabLabel(t, tab.content, "Saved "+out)
	if built.NROPath != "sdmc:/retroarch/cores/game.nro" || len(built.NROArgv) != 1 || built.NROArgv[0] != "sdmc:/roms/nes/game.zip" {
		t.Fatalf("unexpected forwarder paths: %q %v", built.NROPath, built.NROArgv)
	}
	if saved, err := os.Stat(out); err != nil || saved.Size() == 0 {
		t.Fatalf("expected an NSP in the selected location, error = %v", err)
	}
	test.Tap(findVisibleButtonByText(t, tab.content, "Show output"))
	if revealed != out {
		t.Fatalf("revealed path = %q, want %q", revealed, out)
	}

	out = filepath.Join(t.TempDir(), "Application.nsp")
	test.Tap(findButtonByText(t, tab.content, "Application"))
	findTabEntry(t, tab.content, "/switch/NX-Shell.nro").SetText("/switch/Example.nro")
	test.Tap(generate)
	applyUIUpdate(t, updates)
	requireTabLabel(t, tab.content, "Saved "+out)
	if built.NROPath != "sdmc:/switch/Example.nro" || len(built.NROArgv) != 0 {
		t.Fatalf("unexpected application forwarder paths: %q %v", built.NROPath, built.NROArgv)
	}
}

var forwarderTestKeys = []byte("header_key = 0000000000000000000000000000000000000000000000000000000000000000\n" +
	"key_area_key_application_00 = 00000000000000000000000000000000\n")

func useTabTestApp(t *testing.T) {
	t.Helper()
	oldApp, oldState := nxkitApp, state
	nxkitApp = test.NewTempApp(t)
	nxkitApp.Settings().SetTheme(newNXKitTheme())
	state = &appState{}
	t.Cleanup(func() { nxkitApp, state = oldApp, oldState })
}

func writeTabTestFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func visitTabWidgets(object fyne.CanvasObject, visit func(fyne.CanvasObject)) {
	if !object.Visible() {
		return
	}
	visit(object)
	switch object := object.(type) {
	case *container.Scroll:
		visitTabWidgets(object.Content, visit)
	case *container.ThemeOverride:
		visitTabWidgets(object.Content, visit)
	case *fyne.Container:
		for _, child := range object.Objects {
			visitTabWidgets(child, visit)
		}
	}
}

func requireTabLabel(t *testing.T, root fyne.CanvasObject, text string) {
	t.Helper()
	var found bool
	visitTabWidgets(root, func(object fyne.CanvasObject) {
		if label, ok := object.(*widget.Label); ok && label.Text == text {
			found = true
		}
	})
	if !found {
		t.Fatalf("visible label %q not found", text)
	}
}

func findTabEntry(t *testing.T, root fyne.CanvasObject, placeholder string) *widget.Entry {
	t.Helper()
	var found *widget.Entry
	visitTabWidgets(root, func(object fyne.CanvasObject) {
		if entry, ok := object.(*widget.Entry); ok && entry.PlaceHolder == placeholder {
			found = entry
		}
	})
	if found == nil {
		t.Fatalf("visible entry %q not found", placeholder)
	}
	return found
}

func TestForwarderFillFromNROPreservesEdits(t *testing.T) {
	useTabTestApp(t)
	input := makeInspectableNRO(t)
	updates := make(chan func(), 1)
	tab := newForwarderTab(forwarderTabDependencies{
		chooseFile: func(_ string, _ []nativeFileFilter, chosen func(string)) { chosen(input) },
		updateUI:   func(fn func()) { updates <- fn },
	})
	fill := findVisibleButtonByText(t, tab.content, "Fill from NRO…")
	title := findTabEntry(t, tab.content, "NX Shell")
	publisher := findTabEntry(t, tab.content, "joel16")
	path := findTabEntry(t, tab.content, "/switch/NX-Shell.nro")
	path.SetText("/switch/app.nro")
	test.Tap(fill)
	title.SetText("Custom")
	applyUIUpdate(t, updates)
	if title.Text != "Custom" || publisher.Text != "Example Author" || path.Text != "/switch/app.nro" || fill.Disabled() {
		t.Fatal("NRO import should fill only missing fields and allow a second import")
	}
	requireTabLabel(t, tab.content, filepath.Base(input))
	input = filepath.Join(t.TempDir(), "missing.nro")
	test.Tap(fill)
	applyUIUpdate(t, updates)
	requireTabLabelContaining(t, tab.content, "Couldn’t read the NRO")
	if title.Text != "Custom" || publisher.Text != "Example Author" || fill.Disabled() {
		t.Fatal("failed import lost existing edits")
	}
}
