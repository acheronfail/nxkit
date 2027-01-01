package gui

import (
	"context"
	"fmt"
	"slices"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"
	"github.com/acheronfail/nxkit/lib/keys"
	"github.com/acheronfail/nxkit/lib/nsz"
	"github.com/acheronfail/nxkit/lib/packagefile"
	"github.com/acheronfail/nxkit/lib/tools"
)

type toolsTabDependencies struct {
	choosePackages func(func([]string))
	chooseFile     func(title string, filters []nativeFileFilter, onChosen func(string))
	chooseFolder   func(title string, onChosen func(string))
	saveFile       func(title, defaultName string, filters []nativeFileFilter, onChosen func(string))
	split          func(context.Context, string, bool, bool, int64, tools.ProgressFunc) (tools.SplitResult, error)
	merge          func(context.Context, string, bool, tools.ProgressFunc) (string, error)
	compress       func(context.Context, string, string, keys.Keys, nsz.ProgressFunc) error
	decompress     func(context.Context, string, string, nsz.ProgressFunc) error
	openSettings   func()
	useInForwarder func(nroInspection) bool
	reveal         func(string) error
	updateUI       func(func())
}

func defaultToolsTabDependencies() toolsTabDependencies {
	return toolsTabDependencies{
		chooseFile:     chooseNativeFile,
		choosePackages: chooseNativePackages,
		chooseFolder:   chooseNativeDirectory,
		saveFile:       saveNativeFile,
		split:          tools.SplitWithResultContext,
		merge:          tools.MergeWithProgressContext,
		compress:       nsz.CompressNSPWithProgressContext,
		decompress:     nsz.DecompressNSZWithProgressContext,
		reveal:         revealPath,
		updateUI:       fyne.Do,
	}
}

type toolsTab struct {
	tabs        *appTabs
	content     fyne.CanvasObject
	refreshKeys func()
	close       func()
	switchBusy  func() bool
}

type fileTool struct {
	title             string
	runText           string
	runningText       string
	successText       string
	failureText       string
	outputLabel       string
	outputNote        string
	archive           bool
	inPlace           string
	needsKeys         bool
	mergeFolder       bool
	splitInput        bool
	customDestination bool
	outputPath        func(path string, archive bool) (string, error)
	run               func(ctx context.Context, path, destination string, archive, inPlace bool, keyset *keys.Keys, progress tools.ProgressFunc) (fileToolResult, error)
}

func newToolsTab(deps toolsTabDependencies, extra ...*container.TabItem) toolsTab {
	split := newSplitAndRejoinTool(deps)
	convert := newPackageConversionTool(deps)
	live, browse, install, sdCard := newSwitchTools(deps)
	inspect := newPackageInspector(deps, install)
	workspace := newToolsWorkspace(live, []toolsPickerItem{
		singleToolItem(browse), singleToolItem(install), singleToolItem(sdCard), singleToolItem(live.savesPane(deps)),
		singleToolItem(inspect), convert, split, singleToolItem(newNROInspector(deps)),
	}, extra...)
	workspace.picker.SetSelected(split.title)
	return toolsTab{tabs: workspace, content: workspace.content, switchBusy: func() bool {
		return live.installs.running || live.session != nil && live.session.Snapshot().Job.Active()
	}, refreshKeys: func() {
		for _, pane := range convert.panes {
			pane.refresh()
		}
		inspect.refresh()
		install.refresh()
	}, close: func() {
		for _, pane := range slices.Concat(split.panes, convert.panes, []*fileToolPane{inspect}) {
			if pane.job.running() {
				pane.job.cancel()
			}
		}
		if live.installs.cancel != nil {
			live.installs.cancel()
		}
		live.close()
	}}
}

func newSplitAndRejoinTool(deps toolsTabDependencies) toolsPickerItem {
	split := newFileTool(fileTool{
		title: "Split file", runText: "Split", runningText: "Splitting file",
		successText: "File split", failureText: "Couldn’t split the file", outputLabel: "First part",
		archive: true, inPlace: "The parts will replace the original file.",
		outputPath: func(path string, archive bool) (string, error) {
			return tools.SplitFirstPartPath(path, archive), nil
		},
		run: func(ctx context.Context, path, _ string, archive, inPlace bool, _ *keys.Keys, progress tools.ProgressFunc) (fileToolResult, error) {
			result, err := deps.split(ctx, path, archive, inPlace, 0, progress)
			outcome := fileToolResult{path: result.FirstPart}
			if result.ArchiveBitError != nil {
				outcome.warning = true
				outcome.message = "Set the folder’s archive bit on the SD card before using it on the Switch."
			}
			return outcome, err
		},
	}, fileToolSource{label: "file", dropHint: "Drop a file here"}, deps)
	merge := newFileTool(fileTool{
		title: "Rejoin file", runText: "Rejoin", runningText: "Rejoining file",
		successText: "File rejoined", failureText: "Couldn’t rejoin the file", outputLabel: "Output",
		inPlace: "Each original part is removed after it’s copied.", mergeFolder: true,
		outputPath: func(path string, _ bool) (string, error) { return tools.MergeOutputPath(path) },
		run: func(ctx context.Context, path, _ string, _, inPlace bool, _ *keys.Keys, progress tools.ProgressFunc) (fileToolResult, error) {
			output, err := deps.merge(ctx, path, inPlace, progress)
			return fileToolResult{path: output}, err
		},
	}, fileToolSource{label: "first part", dropHint: "Drop the first part (00 or .00) or its folder", splitFolder: true}, deps)
	return toolsPickerItem{
		title: "Split & rejoin", description: toolText("Break a file into numbered parts or put the parts back together."),
		panes: []*fileToolPane{split, merge}, modes: []string{"Split a file", "Rejoin parts"},
	}
}

func newPackageConversionTool(deps toolsTabDependencies) toolsPickerItem {
	operations := []fileTool{
		{
			title: "Compress NSP", runText: "Compress", runningText: "Compressing NSP",
			successText: "NSP compressed", failureText: "Couldn’t compress the NSP", needsKeys: true,
			outputPath: func(path string, _ bool) (string, error) { return nsz.CompressedPath(path) },
			run: func(ctx context.Context, path, out string, _, _ bool, keyset *keys.Keys, progress tools.ProgressFunc) (fileToolResult, error) {
				return fileToolResult{path: out}, deps.compress(ctx, path, out, *keyset, nsz.ProgressFunc(progress))
			},
		},
		{
			title: "Decompress NSZ", runText: "Decompress", runningText: "Decompressing NSZ",
			successText: "NSZ decompressed", failureText: "Couldn’t decompress the NSZ",
			outputPath: func(path string, _ bool) (string, error) { return nsz.DecompressedPath(path) },
			run: func(ctx context.Context, path, out string, _, _ bool, _ *keys.Keys, progress tools.ProgressFunc) (fileToolResult, error) {
				return fileToolResult{path: out}, deps.decompress(ctx, path, out, nsz.ProgressFunc(progress))
			},
		},
		cartridgeConversion(true), cartridgeConversion(false),
	}
	panes := make([]*fileToolPane, len(operations))
	route := func(active *fileToolPane, path string) {
		first, err := toolInputPath(path, true)
		if err != nil {
			active.onInvalid("Choose a different input. " + err.Error())
			return
		}
		for i, operation := range operations {
			if _, err := operation.outputPath(first, false); err == nil {
				panes[i].activate()
				panes[i].drop(path)
				return
			}
		}
		active.onInvalid("Choose an NSP, NSZ, XCI, or XCZ file, or the first part of a split XCI or XCZ.")
	}
	source := fileToolSource{
		label: "package", dropHint: "Drop a package or split cartridge image here",
		filters:     []nativeFileFilter{extensionFilter("Switch packages and first parts", ".nsp", ".nsz", ".xci", ".xcz", ".00")},
		splitFolder: true, route: route,
	}
	for i, operation := range operations {
		operation.outputLabel = "Output"
		operation.customDestination = true
		panes[i] = newFileTool(operation, source, deps)
	}
	plain := widget.RichTextStyle{Inline: true}
	// The bundled monospace font contains ⇄ as a text glyph.
	arrow := widget.RichTextStyle{Inline: true, TextStyle: fyne.TextStyle{Monospace: true}}
	description := widget.NewRichText(
		&widget.TextSegment{Text: "Compress or decompress NSP ", Style: plain},
		&widget.TextSegment{Text: "⇄", Style: arrow},
		&widget.TextSegment{Text: " NSZ and XCI ", Style: plain},
		&widget.TextSegment{Text: "⇄", Style: arrow},
		&widget.TextSegment{Text: " XCZ.", Style: plain},
	)
	description.Wrapping = fyne.TextWrapWord
	return toolsPickerItem{
		title: "Convert package", description: description,
		panes: panes, drop: route,
	}
}

func cartridgeConversion(compress bool) fileTool {
	input, result, run, running := "XCZ", "XCI", "Decompress", "Decompressing"
	if compress {
		input, result, run, running = "XCI", "XCZ", "Compress", "Compressing"
	}
	return fileTool{
		title:   run + " " + input,
		runText: run, runningText: running + " " + input, successText: result + " saved",
		failureText: "Couldn’t convert the " + input, splitInput: true, needsKeys: compress,
		outputNote: "Converting a cartridge image rebuilds its layout.",
		outputPath: func(path string, _ bool) (string, error) { return packagefile.CartridgeOutputPath(path, compress) },
		run: func(ctx context.Context, path, out string, _, _ bool, keyset *keys.Keys, progress tools.ProgressFunc) (fileToolResult, error) {
			var k keys.Keys
			if keyset != nil {
				k = *keyset
			}
			stats, err := packagefile.ConvertCartridge(ctx, path, out, compress, k, packagefile.ProgressFunc(progress))
			if err != nil {
				return fileToolResult{}, err
			}
			return fileToolResult{path: out, message: fmt.Sprintf(
				"%d entries converted. Size changed from %s to %s.",
				stats.ChangedEntries, formatBytes(stats.InputSize), formatBytes(stats.OutputSize))}, nil
		},
	}
}
