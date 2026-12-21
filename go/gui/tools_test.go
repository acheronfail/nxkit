package gui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/storage"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
	"github.com/acheronfail/nxkit/lib/keys"
	"github.com/acheronfail/nxkit/lib/nsz"
	"github.com/acheronfail/nxkit/lib/pfs0"
	"github.com/acheronfail/nxkit/lib/tools"
	"github.com/stretchr/testify/require"
)

func TestToolsReviewInputBeforeRunningAndAllowCancel(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newNXKitTheme())
	oldState := state
	state = &appState{Keys: &keys.Keys{}}
	t.Cleanup(func() {
		state = oldState
	})

	tests := []struct {
		name                  string
		toolTitle             string
		mode                  string
		chooseText            string
		runText               string
		path                  string
		configure             func(*toolsTabDependencies, *blockingToolsOperation)
		canChooseWhileRunning bool
	}{
		{
			name:       "split",
			toolTitle:  "Split & rejoin",
			chooseText: "Choose file…",
			runText:    "Split",
			path:       filepath.Join(t.TempDir(), "rawnand.bin"),
			configure: func(deps *toolsTabDependencies, op *blockingToolsOperation) {
				deps.split = func(ctx context.Context, _ string, _, _ bool, _ int64, _ tools.ProgressFunc) (tools.SplitResult, error) {
					_, err := op.run(ctx)
					return tools.SplitResult{}, err
				}
			},
		},
		{
			name:       "merge",
			toolTitle:  "Split & rejoin",
			mode:       "Rejoin parts",
			chooseText: "Choose first part…",
			runText:    "Rejoin",
			path:       filepath.Join(t.TempDir(), "rawnand.bin.00"),
			configure: func(deps *toolsTabDependencies, op *blockingToolsOperation) {
				deps.merge = func(ctx context.Context, _ string, _ bool, _ tools.ProgressFunc) (string, error) {
					return op.run(ctx)
				}
			},
		},
		{
			name:                  "compress",
			toolTitle:             "Convert package",
			chooseText:            "Choose package…",
			runText:               "Compress",
			path:                  filepath.Join(t.TempDir(), "game.nsp"),
			canChooseWhileRunning: true,
			configure: func(deps *toolsTabDependencies, op *blockingToolsOperation) {
				deps.compress = func(ctx context.Context, _, _ string, _ keys.Keys, _ nsz.ProgressFunc) error {
					_, err := op.run(ctx)
					return err
				}
			},
		},
		{
			name:                  "decompress",
			toolTitle:             "Convert package",
			chooseText:            "Choose package…",
			runText:               "Decompress",
			path:                  filepath.Join(t.TempDir(), "game.nsz"),
			canChooseWhileRunning: true,
			configure: func(deps *toolsTabDependencies, op *blockingToolsOperation) {
				deps.decompress = func(ctx context.Context, _, _ string, _ nsz.ProgressFunc) error {
					_, err := op.run(ctx)
					return err
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := os.WriteFile(tt.path, nil, 0o644); err != nil {
				t.Fatal(err)
			}

			op := newBlockingToolsOperation()
			deps := inactiveToolsTabDependencies(t)
			updates := make(chan func(), 1)
			deps.updateUI = func(update func()) { updates <- update }
			deps.chooseFile = func(title string, _ []nativeFileFilter, onChosen func(string)) {
				if title != tt.chooseText {
					t.Errorf("choose file title = %q, want %q", title, tt.chooseText)
				}
				onChosen(tt.path)
			}
			tt.configure(&deps, op)

			tab := newToolsTab(deps).content
			test.Tap(findVisibleButtonByText(t, tab, tt.toolTitle))
			if tt.mode != "" {
				selectSplitMode(t, tab, tt.mode)
			}
			chooseButton := findButtonByText(t, tab, tt.chooseText)

			if !chooseButton.Visible() {
				t.Fatalf("%q hidden before operation starts", tt.chooseText)
			}
			if got := visibleButtonCountByText(tab, "Cancel"); got != 0 {
				t.Fatalf("visible cancel buttons before operation = %d, want 0", got)
			}

			test.Tap(chooseButton)
			if visibleButtonCountByText(tab, "Cancel") != 0 {
				t.Fatal("choosing an input put the tool into the running state")
			}
			select {
			case <-op.started:
				t.Fatal("choosing an input started the operation")
			default:
			}
			run := findVisibleButtonByText(t, tab, tt.runText)
			test.Tap(run)
			waitForClosed(t, op.started, "operation to start")

			if !tt.canChooseWhileRunning {
				require.True(t, chooseButton.Disabled(), "picker enabled while operation is running")
			}
			cancelButton := findVisibleButtonByText(t, tab, "Cancel")
			test.Tap(cancelButton)
			waitForClosed(t, op.canceled, "operation to be canceled")

			applyUIUpdate(t, updates)
			if visibleButtonCountByText(tab, "Cancel") != 0 {
				t.Fatal("picker and cancel button did not reset after cancellation")
			}
			requireTabLabel(t, tab, "Canceled")
			requireToolProgressHidden(t, tab)
			test.Tap(findVisibleButtonByText(t, tab, "Dismiss"))
			requireTabLabel(t, tab, filepath.Base(tt.path))
			require.False(t, findVisibleButtonByText(t, tab, tt.runText).Disabled())
			require.Zero(t, visibleButtonCountByText(tab, "Activity (1)"))
		})
	}
}

func TestToolsKeepResultUntilAskedToShowOutput(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newNXKitTheme())
	path := filepath.Join(t.TempDir(), "game.nsz")
	_, err := pfs0.Build(path, []pfs0.BuildEntry{{Name: "readme.txt", Data: []byte("package data")}})
	require.NoError(t, err)
	destination := t.TempDir()
	out := filepath.Join(destination, "game.nsp")
	deps := defaultToolsTabDependencies()
	updates := make(chan func(), 8)
	deps.updateUI = func(update func()) { updates <- update }
	deps.chooseFile = func(_ string, _ []nativeFileFilter, chosen func(string)) { chosen(path) }
	deps.chooseFolder = func(title string, chosen func(string)) {
		require.Equal(t, "Choose an output folder", title)
		chosen(destination)
	}
	var revealed string
	deps.reveal = func(path string) error {
		revealed = path
		return nil
	}

	tab := newToolsTab(deps).content
	test.Tap(findVisibleButtonByText(t, tab, "Convert package"))
	test.Tap(findButtonByText(t, tab, "Choose package…"))
	test.Tap(findVisibleButtonByText(t, tab, "Change output folder…"))
	requireTabLabel(t, tab, destination)
	test.Tap(findVisibleButtonByText(t, tab, "Decompress"))
	for visibleButtonCountByText(tab, "Show output") == 0 {
		applyUIUpdate(t, updates)
	}
	require.FileExists(t, out)
	require.NoFileExists(t, filepath.Join(filepath.Dir(path), "game.nsp"))
	if revealed != "" {
		t.Fatalf("completion automatically opened %s", revealed)
	}
	test.Tap(findVisibleButtonByText(t, tab, "Show output"))
	if revealed != out {
		t.Fatalf("revealed path = %q, want %q", revealed, out)
	}
	test.Tap(findVisibleButtonByText(t, tab, "Dismiss"))
	require.Zero(t, visibleButtonCountByText(tab, "Show output"))
	require.Zero(t, visibleButtonCountByText(tab, "Activity (1)"))
	require.FileExists(t, out)
}

func TestToolsInPlaceResultRequiresChoosingInputAgain(t *testing.T) {
	for _, canceled := range []bool{true, false} {
		name := "failed"
		if canceled {
			name = "canceled"
		}
		t.Run(name, func(t *testing.T) {
			useTabTestApp(t)
			input := filepath.Join(t.TempDir(), "backup.bin")
			require.NoError(t, os.WriteFile(input, nil, 0o644))
			updates := make(chan func(), 1)
			deps := inactiveToolsTabDependencies(t)
			deps.updateUI = func(update func()) { updates <- update }
			deps.chooseFile = func(_ string, _ []nativeFileFilter, chosen func(string)) { chosen(input) }
			deps.split = func(ctx context.Context, _ string, _, inPlace bool, _ int64, _ tools.ProgressFunc) (tools.SplitResult, error) {
				if !inPlace {
					return tools.SplitResult{}, errors.New("expected to split in place")
				}
				if canceled {
					<-ctx.Done()
					return tools.SplitResult{}, ctx.Err()
				}
				return tools.SplitResult{}, errors.New("write failed")
			}
			tab := newToolsTab(deps)
			defer tab.close()
			window := test.NewTempWindow(t, tab.content)
			oldWindow := mainWindow
			mainWindow = window
			t.Cleanup(func() { mainWindow = oldWindow })
			tap := func(text string) { test.Tap(findVisibleButtonByText(t, tab.content, text)) }
			tap("Choose file…")
			var keep *widget.Check
			visitTabWidgets(tab.content, func(object fyne.CanvasObject) {
				if check, ok := object.(*widget.Check); ok && check.Text == "Keep original file" {
					keep = check
				}
			})
			require.NotNil(t, keep)
			keep.SetChecked(false)
			tap("Split")
			popup, ok := window.Canvas().Overlays().Top().(*widget.PopUp)
			require.True(t, ok)
			test.Tap(findVisibleButtonByText(t, popup.Content, "Split in place"))
			if canceled {
				tap("Cancel")
			}
			applyUIUpdate(t, updates)
			if canceled {
				requireTabLabel(t, tab.content, "Canceled")
			} else {
				requireTabLabel(t, tab.content, "Couldn’t split the file")
				requireTabLabelContaining(t, tab.content, "write failed")
			}
			requireTabLabelContaining(t, tab.content, "The original may have changed and the output may be incomplete.")
			requireToolProgressHidden(t, tab.content)
			require.Zero(t, visibleButtonCountByText(tab.content, "Split"))
			tap("Dismiss")
			require.True(t, findVisibleButtonByText(t, tab.content, "Split").Disabled())
			tap("Choose file…")
			require.False(t, findVisibleButtonByText(t, tab.content, "Split").Disabled())
			require.True(t, keep.Checked)
		})
	}
}

func TestToolsCompressionUpdatesAfterAddingKeys(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newNXKitTheme())
	oldState := state
	state = &appState{}
	t.Cleanup(func() { state = oldState })

	deps := inactiveToolsTabDependencies(t)
	path := filepath.Join(t.TempDir(), "game.nsp")
	require.NoError(t, os.WriteFile(path, nil, 0o644))
	deps.chooseFile = func(_ string, _ []nativeFileFilter, chosen func(string)) { chosen(path) }
	tab := newToolsTab(deps)
	test.Tap(findVisibleButtonByText(t, tab.content, "Convert package"))
	test.Tap(findVisibleButtonByText(t, tab.content, "Choose package…"))
	requireTabLabel(t, tab.content, "game.nsz")
	requireTabLabel(t, tab.content, "Compression requires prod.keys.")
	run := findVisibleButtonByText(t, tab.content, "Compress")
	require.True(t, run.Disabled())
	require.False(t, findVisibleButtonByText(t, tab.content, "Choose another package…").Disabled())
	state.Keys = &keys.Keys{}
	tab.refreshKeys()
	require.False(t, run.Disabled())
}

func TestToolsConversionCanReviewAnotherFormatDuringAJob(t *testing.T) {
	useTabTestApp(t)
	state.Keys = &keys.Keys{}
	dir := t.TempDir()
	packagePath := filepath.Join(dir, "package.nsp")
	cartridge := filepath.Join(dir, "cartridge.XCI.00")
	unsupported := filepath.Join(dir, "split-package.nsz.00")
	for _, path := range []string{packagePath, cartridge, unsupported} {
		require.NoError(t, os.WriteFile(path, nil, 0o644))
	}

	selected := packagePath
	job := newBlockingToolsOperation()
	updates := make(chan func(), 1)
	deps := inactiveToolsTabDependencies(t)
	deps.updateUI = func(f func()) { updates <- f }
	deps.chooseFile = func(_ string, filters []nativeFileFilter, chosen func(string)) {
		require.Len(t, filters, 1)
		require.Equal(t, []string{"nsp", "nsz", "xci", "xcz", "00"}, filters[0].extensions)
		chosen(selected)
	}
	deps.compress = func(ctx context.Context, _, _ string, _ keys.Keys, _ nsz.ProgressFunc) error {
		_, err := job.run(ctx)
		return err
	}

	tab := newToolsTab(deps)
	defer tab.close()
	tap := func(text string) { test.Tap(findVisibleButtonByText(t, tab.content, text)) }
	tap("Convert package")
	tap("Choose package…")
	tap("Compress")
	waitForClosed(t, job.started, "NSP compression to start")
	selected = cartridge
	tap("Choose another package…")
	requireTabLabel(t, tab.content, "cartridge.XCI.00")
	requireTabLabel(t, tab.content, "cartridge.xcz")
	require.False(t, findVisibleButtonByText(t, tab.content, "Compress").Disabled())
	require.Zero(t, visibleButtonCountByText(tab.content, "Cancel"))

	selected = unsupported
	tap("Choose another package…")
	requireTabLabelContaining(t, tab.content, "first part of a split XCI or XCZ")
	requireTabLabel(t, tab.content, "cartridge.xcz")

	tap("Activity (1)")
	tap("Compress NSP · Starting…")
	tap("Cancel")
	waitForClosed(t, job.canceled, "NSP compression to be canceled")
	applyUIUpdate(t, updates)
	requireTabLabel(t, tab.content, "Canceled")
}

func TestToolsActivityTracksConcurrentJobsAcrossToolSwitches(t *testing.T) {
	test.NewTempApp(t).Settings().SetTheme(newNXKitTheme())
	dir := t.TempDir()
	splitInput := filepath.Join(dir, "backup.bin")
	nszInput := filepath.Join(dir, "game.nsz")
	output := filepath.Join(dir, "game.nsp")
	for _, path := range []string{splitInput, nszInput} {
		require.NoError(t, os.WriteFile(path, nil, 0o644))
	}

	updates := make(chan func(), 16)
	splitStarted := make(chan struct{})
	splitCanceled := make(chan struct{})
	reportSplit := make(chan struct{})
	decompressStarted := make(chan struct{})
	finishDecompress := make(chan struct{})
	testDone := make(chan struct{})
	t.Cleanup(func() { close(testDone) })
	deps := inactiveToolsTabDependencies(t)
	deps.updateUI = func(f func()) { updates <- f }
	deps.chooseFile = func(title string, _ []nativeFileFilter, chosen func(string)) {
		switch title {
		case "Choose file…":
			chosen(splitInput)
		case "Choose package…":
			chosen(nszInput)
		default:
			t.Fatalf("unexpected picker %q", title)
		}
	}
	deps.split = func(ctx context.Context, _ string, _, _ bool, _ int64, progress tools.ProgressFunc) (tools.SplitResult, error) {
		close(splitStarted)
		select {
		case <-reportSplit:
			progress(3, 8)
		case <-testDone:
			return tools.SplitResult{}, context.Canceled
		}
		select {
		case <-ctx.Done():
			close(splitCanceled)
		case <-testDone:
		}
		return tools.SplitResult{}, context.Canceled
	}
	deps.decompress = func(ctx context.Context, _, _ string, _ nsz.ProgressFunc) error {
		close(decompressStarted)
		select {
		case <-finishDecompress:
			return nil
		case <-testDone:
			return context.Canceled
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	var revealed string
	deps.reveal = func(path string) error { revealed = path; return nil }

	tab := newToolsTab(deps).content
	tabs := newAppTabs(container.NewTabItem("Tools", tab), container.NewTabItem("Settings", widget.NewLabel("Settings")))
	window := test.NewTempWindow(t, tabs.content)
	window.Resize(fyne.NewSize(480, 500))
	tap := func(label string) { test.Tap(findVisibleButtonByText(t, tab, label)) }
	var picker *fyne.Container
	visitTabWidgets(tab, func(object fyne.CanvasObject) {
		if group, ok := object.(*fyne.Container); ok {
			if _, ok := group.Layout.(*toolsPickerLayout); ok {
				picker = group
			}
		}
	})
	require.NotNil(t, picker)
	countIndicators := func() int {
		count := 0
		visitTabWidgets(picker, func(object fyne.CanvasObject) {
			if _, ok := object.(*widget.Activity); ok {
				count++
			}
			if label, ok := object.(*widget.Label); ok {
				t.Errorf("unexpected sidebar label %q", label.Text)
			}
		})
		return count
	}
	require.Zero(t, visibleButtonCountByText(tab, "Activity"))
	require.Zero(t, countIndicators())
	tap("Choose file…")
	tap("Split")
	waitForClosed(t, splitStarted, "the split to start")
	require.Equal(t, 1, countIndicators())

	tap("Convert package")
	tap("Choose package…")
	requireTabLabel(t, tab, "game.nsz")
	tap("Decompress")
	waitForClosed(t, decompressStarted, "decompression to start")
	require.Equal(t, 2, countIndicators())

	tabs.SelectIndex(1)
	close(reportSplit)
	applyUIUpdate(t, updates)
	require.Equal(t, 1, tabs.selected, "background progress changed the app tab")
	tabs.SelectIndex(0)
	requireTabLabel(t, tab, "Decompressing NSZ…")

	tap("Activity (2)")
	requireTabLabel(t, tab, "backup.bin")
	tap("Split file · 37%")
	requireTabLabel(t, tab, "Splitting file · 37% · 3 B of 8 B")
	var viewport *container.Scroll
	visitTabWidgets(tab, func(object fyne.CanvasObject) {
		if scroll, ok := object.(*container.Scroll); ok {
			viewport = scroll
		}
	})
	require.NotNil(t, viewport)
	cancel := findVisibleButtonByText(t, tab, "Cancel")
	driver := fyne.CurrentApp().Driver()
	cancelBottom := driver.AbsolutePositionForObject(cancel).Y + cancel.Size().Height
	viewportBottom := driver.AbsolutePositionForObject(viewport).Y + viewport.Size().Height
	require.LessOrEqual(t, cancelBottom, viewportBottom, "Cancel should be visible when returning to a running job")
	tap("Cancel")
	waitForClosed(t, splitCanceled, "cancellation of the split")
	applyUIUpdate(t, updates)
	requireTabLabel(t, tab, "Canceled")
	require.Equal(t, 1, countIndicators())

	close(finishDecompress)
	applyUIUpdate(t, updates)
	requireTabLabel(t, tab, "Canceled")
	require.Zero(t, countIndicators())
	require.Empty(t, revealed, "background completion revealed an output")
	tap("Activity (2)")
	tap("Decompress NSZ · Complete")
	requireTabLabel(t, tab, "NSZ decompressed")
	tap("Show output")
	require.Equal(t, output, revealed)
	tap("Dismiss")
	tap("Activity (1)")
	tap("Split file · Canceled")
	requireTabLabel(t, tab, "Canceled")
	tap("Dismiss")
	require.Zero(t, visibleButtonCountByText(tab, "Activity"))
	require.Zero(t, visibleButtonCountByText(tab, "Activity (1)"))
}

func TestToolsDropOnPickerAndDetailAtDesktopAndCompactWidths(t *testing.T) {
	useTabTestApp(t)
	window := test.NewTempWindow(t, nil)
	originalWindow := mainWindow
	mainWindow = window
	setActiveWindowDropHandler(windowDropHandlerTools)
	t.Cleanup(func() {
		mainWindow = originalWindow
		registerWindowDropHandler(windowDropHandlerTools, nil)
		setActiveWindowDropHandler("")
	})
	deps := inactiveToolsTabDependencies(t)
	folder := filepath.Join(t.TempDir(), "pack_split.nsp")
	require.NoError(t, os.Mkdir(folder, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(folder, "00"), nil, 0o644))
	replacement := filepath.Join(t.TempDir(), "replacement.00")
	require.NoError(t, os.WriteFile(replacement, nil, 0o644))
	packagePath := filepath.Join(t.TempDir(), "demo.NSZ")
	require.NoError(t, os.WriteFile(packagePath, nil, 0o644))

	drop := func(target fyne.CanvasObject, path string) {
		position := fyne.CurrentApp().Driver().AbsolutePositionForObject(target)
		position = position.Add(fyne.NewPos(target.Size().Width/2, target.Size().Height/2))
		dispatchWindowDrop(position, []fyne.URI{storage.NewFileURI(path)})
	}
	for _, width := range []float32{960, 480} {
		tab := newToolsTab(deps).content
		window.SetContent(tab)
		window.Resize(fyne.NewSize(width, 560))
		split := findVisibleButtonByText(t, tab, "Split & rejoin")
		convert := findVisibleButtonByText(t, tab, "Convert package")
		inspectNRO := findVisibleButtonByText(t, tab, "Inspect NRO")
		driver := fyne.CurrentApp().Driver()
		splitPosition := driver.AbsolutePositionForObject(split)
		convertPosition := driver.AbsolutePositionForObject(convert)
		if width == 480 {
			require.Equal(t, splitPosition.Y, convertPosition.Y)
			require.Less(t, splitPosition.X, convertPosition.X)
		} else {
			require.Less(t, splitPosition.Y, convertPosition.Y)
			require.Equal(t, splitPosition.X, convertPosition.X)
		}
		var pickerSurface *panelBackground
		var pickerScroll *container.Scroll
		headings := make(map[string]*widget.RichText)
		visitTabWidgets(tab, func(object fyne.CanvasObject) {
			if surface, ok := object.(*panelBackground); ok && surface.fillName == panelSurfaceColor && pickerSurface == nil {
				pickerSurface = surface
			}
			if scroll, ok := object.(*container.Scroll); ok && pickerScroll == nil {
				pickerScroll = scroll
			}
			if heading, ok := object.(*widget.RichText); ok {
				headings[heading.String()] = heading
			}
		})
		require.NotNil(t, pickerSurface)
		fileHeading := headings["FILES"]
		require.NotNil(t, fileHeading)
		require.NotNil(t, pickerScroll)
		lastChoiceBottom := driver.AbsolutePositionForObject(inspectNRO).Y + inspectNRO.Size().Height
		if width == 480 {
			require.Greater(t, pickerScroll.Content.Size().Height, pickerScroll.Size().Height)
		} else {
			pickerBottom := driver.AbsolutePositionForObject(pickerSurface).Y + pickerSurface.Size().Height
			require.Less(t, lastChoiceBottom, pickerBottom, "the desktop picker should enclose all tool choices")
		}
		drop(convert, packagePath)
		requireTabLabel(t, tab, "demo.NSZ")
		requireTabLabel(t, tab, "demo.nsp")
		require.False(t, findVisibleButtonByText(t, tab, "Decompress").Disabled())
		test.Tap(split)
		selectSplitMode(t, tab, "Rejoin parts")
		drop(split, folder)
		requireTabLabel(t, tab, "pack_split.nsp")
		requireTabLabel(t, tab, "pack_split_merged.nsp")
		test.TapCanvas(window.Canvas(), driver.AbsolutePositionForObject(fileHeading).Add(fyne.NewPos(12, fileHeading.Size().Height/2)))
		requireTabLabel(t, tab, "pack_split_merged.nsp")
		drop(findVisibleButtonByText(t, tab, "Choose another first part…"), replacement)
		requireTabLabel(t, tab, "replacement.00")
		requireTabLabel(t, tab, "replacement")
		require.Zero(t, visibleButtonCountByText(tab, "Cancel"))

		switchHeading := headings["CONNECTED SWITCH"]
		require.NotNil(t, switchHeading)
		require.Greater(t, driver.AbsolutePositionForObject(switchHeading).Y, lastChoiceBottom)
		pickerScroll.ScrollToBottom()
		send := findVisibleButtonByText(t, tab, "SD Card")
		require.True(t, positionInObject(driver.AbsolutePositionForObject(send).Add(fyne.NewPos(5, 5)), pickerScroll))
		drop(send, replacement)
		require.NotNil(t, findVisibleButtonByText(t, tab, "Connect USB"))
		requireTabLabel(t, tab, "Connect a Switch to access its SD card.")
	}
}

func TestToolsSplitArchiveAndMergeFromFolder(t *testing.T) {
	useTabTestApp(t)
	input := filepath.Join(t.TempDir(), "backup.nsp")
	original := []byte("split and merge fixture")
	require.NoError(t, os.WriteFile(input, original, 0o644))
	firstPart := tools.SplitFirstPartPath(input, true)
	folder := filepath.Dir(firstPart)
	merged, err := tools.MergeOutputPath(firstPart)
	require.NoError(t, err)

	deps := defaultToolsTabDependencies()
	split := deps.split
	deps.split = func(ctx context.Context, path string, archive, inPlace bool, size int64, progress tools.ProgressFunc) (tools.SplitResult, error) {
		result, err := split(ctx, path, archive, inPlace, size, progress)
		result.ArchiveBitError = errors.New("archive bit unavailable")
		return result, err
	}
	updates := make(chan func(), 8)
	deps.updateUI = func(f func()) { updates <- f }
	deps.chooseFile = func(_ string, _ []nativeFileFilter, chosen func(string)) { chosen(input) }
	deps.chooseFolder = func(_ string, chosen func(string)) { chosen(folder) }
	tab := newToolsTab(deps).content
	window := test.NewTempWindow(t, tab)
	originalWindow := mainWindow
	mainWindow = window
	t.Cleanup(func() { mainWindow = originalWindow })
	tap := func(label string) { test.Tap(findVisibleButtonByText(t, tab, label)) }
	tap("Choose file…")
	var format *widget.Accordion
	var keep *widget.Check
	visitTabWidgets(tab, func(obj fyne.CanvasObject) {
		switch obj := obj.(type) {
		case *widget.Accordion:
			format = obj
		case *widget.Check:
			if obj.Text == "Keep original file" {
				keep = obj
			}
		}
	})
	require.NotNil(t, format)
	require.NotNil(t, keep)
	require.True(t, keep.Checked)
	format.Open(0)
	archive := format.Items[0].Detail.(*widget.Check)
	archive.SetChecked(true)
	requireTabLabel(t, tab, "00")
	requireTabLabel(t, tab, folder)

	keep.SetChecked(false)
	tap("Split")
	popup, ok := window.Canvas().Overlays().Top().(*widget.PopUp)
	require.True(t, ok, "in-place work requires confirmation")
	test.Tap(findVisibleButtonByText(t, popup.Content, "Cancel"))
	require.Empty(t, updates)
	require.NoFileExists(t, firstPart)

	keep.SetChecked(true)
	tap("Split")
	for visibleButtonCountByText(tab, "Show output") == 0 {
		applyUIUpdate(t, updates)
	}
	requireTabLabel(t, tab, "File split with warning")
	requireTabLabelContaining(t, tab, "Set the folder’s archive bit")
	partData, err := os.ReadFile(firstPart)
	require.NoError(t, err)
	require.Equal(t, original, partData)

	selectSplitMode(t, tab, "Rejoin parts")
	requireTabLabel(t, tab, "Drop the first part (00 or .00) or its folder")
	tap("Choose split folder…")
	requireTabLabel(t, tab, filepath.Base(folder))
	requireTabLabel(t, tab, filepath.Base(merged))
	tap("Rejoin")
	for visibleButtonCountByText(tab, "Show output") == 0 {
		applyUIUpdate(t, updates)
	}
	requireTabLabel(t, tab, "File rejoined")
	data, err := os.ReadFile(merged)
	require.NoError(t, err)
	require.Equal(t, original, data)
	require.FileExists(t, input)
	require.FileExists(t, firstPart)
	tap("Activity (2)")
	tap("Split file · Completed with warning")
	requireTabLabel(t, tab, "File split with warning")
}

func selectSplitMode(t *testing.T, view fyne.CanvasObject, mode string) {
	t.Helper()
	var modes *widget.RadioGroup
	visitTabWidgets(view, func(object fyne.CanvasObject) {
		if group, ok := object.(*widget.RadioGroup); ok {
			modes = group
		}
	})
	require.NotNil(t, modes)
	modes.SetSelected(mode)
	require.Equal(t, mode, modes.Selected)
}

type blockingToolsOperation struct {
	started  chan struct{}
	canceled chan struct{}
}

func newBlockingToolsOperation() *blockingToolsOperation {
	return &blockingToolsOperation{
		started:  make(chan struct{}),
		canceled: make(chan struct{}),
	}
}

func (o *blockingToolsOperation) run(ctx context.Context) (string, error) {
	close(o.started)
	<-ctx.Done()
	close(o.canceled)
	return "", ctx.Err()
}

func inactiveToolsTabDependencies(t *testing.T) toolsTabDependencies {
	t.Helper()

	inactive := func() (string, error) {
		t.Helper()
		t.Fatal("unexpected tool operation")
		return "", errors.New("unexpected tool operation")
	}

	return toolsTabDependencies{
		chooseFile: func(string, []nativeFileFilter, func(string)) {
			t.Fatal("unexpected file chooser")
		},
		split: func(context.Context, string, bool, bool, int64, tools.ProgressFunc) (tools.SplitResult, error) {
			_, err := inactive()
			return tools.SplitResult{}, err
		},
		merge: func(context.Context, string, bool, tools.ProgressFunc) (string, error) {
			return inactive()
		},
		compress: func(context.Context, string, string, keys.Keys, nsz.ProgressFunc) error {
			_, err := inactive()
			return err
		},
		decompress: func(context.Context, string, string, nsz.ProgressFunc) error {
			_, err := inactive()
			return err
		},
	}
}

func findButtonByText(t *testing.T, object fyne.CanvasObject, text string) *widget.Button {
	t.Helper()
	for _, button := range findButtonsByText(object, text) {
		return button
	}
	t.Fatalf("button %q not found", text)
	return nil
}

func findVisibleButtonByText(t *testing.T, object fyne.CanvasObject, text string) *widget.Button {
	t.Helper()
	for _, button := range findButtonsByText(object, text) {
		if button.Visible() {
			return button
		}
	}
	t.Fatalf("visible button %q not found", text)
	return nil
}

func visibleButtonCountByText(object fyne.CanvasObject, text string) int {
	count := 0
	for _, button := range findButtonsByText(object, text) {
		if button.Visible() {
			count++
		}
	}
	return count
}

func findButtonsByText(object fyne.CanvasObject, text string) []*widget.Button {
	var buttons []*widget.Button
	if button, ok := object.(*widget.Button); ok && button.Text == text {
		buttons = append(buttons, button)
	}
	if scroll, ok := object.(*container.Scroll); ok {
		return findButtonsByText(scroll.Content, text)
	}
	if themed, ok := object.(*container.ThemeOverride); ok {
		return findButtonsByText(themed.Content, text)
	}
	if container, ok := object.(*fyne.Container); ok {
		for _, child := range container.Objects {
			buttons = append(buttons, findButtonsByText(child, text)...)
		}
	}
	return buttons
}

func waitForClosed(t *testing.T, done <-chan struct{}, description string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for %s", description)
	}
}

// Fyne's test driver runs fyne.Do immediately on the calling goroutine.
// Deliver worker updates on the test goroutine to match the desktop UI.
func applyUIUpdate(t *testing.T, updates <-chan func()) {
	t.Helper()
	select {
	case update := <-updates:
		update()
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for a UI update")
	}
}
