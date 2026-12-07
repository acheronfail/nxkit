package gui

import (
	"context"

	"fyne.io/fyne/v2"
	"github.com/acheronfail/nxkit/lib/keys"
	"github.com/acheronfail/nxkit/lib/nsz"
	"github.com/acheronfail/nxkit/lib/tools"
)

type toolsTabDependencies struct {
	chooseFile     func(title string, filters []nativeFileFilter, onChosen func(string))
	chooseFolder   func(title string, onChosen func(string))
	saveFile       func(title, defaultName string, filters []nativeFileFilter, onChosen func(string))
	split          func(context.Context, string, bool, bool, int64, tools.ProgressFunc) (tools.SplitResult, error)
	merge          func(context.Context, string, bool, tools.ProgressFunc) (string, error)
	compress       func(context.Context, string, keys.Keys, tools.ProgressFunc) (string, error)
	decompress     func(context.Context, string, tools.ProgressFunc) (string, error)
	openSettings   func()
	useInForwarder func(nroInspection) bool
	reveal         func(string) error
	updateUI       func(func())
}

func defaultToolsTabDependencies() toolsTabDependencies {
	return toolsTabDependencies{
		chooseFile:   chooseNativeFile,
		chooseFolder: chooseNativeDirectory,
		saveFile:     saveNativeFile,
		split:        tools.SplitWithResultContext,
		merge:        tools.MergeWithProgressContext,
		compress:     tools.CompressNSZWithProgressContext,
		decompress:   tools.DecompressNSZWithProgressContext,
		reveal:       revealPath,
		updateUI:     fyne.Do,
	}
}

type toolsTab struct {
	content     fyne.CanvasObject
	refreshKeys func()
	close       func()
}

type fileTool struct {
	title       string
	description string
	chooseText  string
	filters     []nativeFileFilter
	runText     string
	runningText string
	successText string
	failureText string
	outputLabel string
	archive     bool
	inPlace     string
	needsKeys   bool
	mergeFolder bool
	outputPath  func(path string, archive bool) (string, error)
	run         func(ctx context.Context, path string, archive, inPlace bool, keyset *keys.Keys, progress tools.ProgressFunc) (fileToolResult, error)
}

func newToolsTab(deps toolsTabDependencies) toolsTab {
	split := newFileTool(fileTool{
		title: "Split file", description: "Break one file into numbered parts you can rejoin later.",
		chooseText: "Choose file…", runText: "Split", runningText: "Splitting file",
		successText: "File split", failureText: "Couldn’t split the file", outputLabel: "First part",
		archive: true, inPlace: "The parts will replace the original file.",
		outputPath: func(path string, archive bool) (string, error) {
			return tools.SplitFirstPartPath(path, archive), nil
		},
		run: func(ctx context.Context, path string, archive, inPlace bool, _ *keys.Keys, progress tools.ProgressFunc) (fileToolResult, error) {
			result, err := deps.split(ctx, path, archive, inPlace, 0, progress)
			outcome := fileToolResult{path: result.FirstPart}
			if result.ArchiveBitError != nil {
				outcome.message = "Set the folder’s archive bit on the SD card before using it on the Switch."
			}
			return outcome, err
		},
	}, deps)
	merge := newFileTool(fileTool{
		title: "Rejoin file", description: "Put a split file back together. Start with 00 or a file ending in .00.",
		chooseText: "Choose first part…", runText: "Rejoin", runningText: "Rejoining file",
		successText: "File rejoined", failureText: "Couldn’t rejoin the file", outputLabel: "Output",
		inPlace: "Each original part is removed after it’s copied.", mergeFolder: true,
		outputPath: func(path string, _ bool) (string, error) { return tools.MergeOutputPath(path) },
		run: func(ctx context.Context, path string, _, inPlace bool, _ *keys.Keys, progress tools.ProgressFunc) (fileToolResult, error) {
			output, err := deps.merge(ctx, path, inPlace, progress)
			return fileToolResult{path: output}, err
		},
	}, deps)
	compress := newFileTool(fileTool{
		title: "Compress NSP", description: "Save an .nsp file as a compressed .nsz file.",
		chooseText: "Choose NSP…", filters: []nativeFileFilter{extensionFilter("NSP packages", ".nsp")},
		runText: "Compress", runningText: "Compressing NSP",
		successText: "NSP compressed", failureText: "Couldn’t compress the NSP", outputLabel: "Output", needsKeys: true,
		outputPath: func(path string, _ bool) (string, error) { return nsz.CompressedPath(path) },
		run: func(ctx context.Context, path string, _, _ bool, keyset *keys.Keys, progress tools.ProgressFunc) (fileToolResult, error) {
			output, err := deps.compress(ctx, path, *keyset, progress)
			return fileToolResult{path: output}, err
		},
	}, deps)
	decompress := newFileTool(fileTool{
		title: "Decompress NSZ", description: "Convert an .nsz file back to .nsp.",
		chooseText: "Choose NSZ…", filters: []nativeFileFilter{extensionFilter("NSZ packages", ".nsz")},
		runText: "Decompress", runningText: "Decompressing NSZ",
		successText: "NSZ decompressed", failureText: "Couldn’t decompress the NSZ", outputLabel: "Output",
		outputPath: func(path string, _ bool) (string, error) { return nsz.DecompressedPath(path) },
		run: func(ctx context.Context, path string, _, _ bool, _ *keys.Keys, progress tools.ProgressFunc) (fileToolResult, error) {
			output, err := deps.decompress(ctx, path, progress)
			return fileToolResult{path: output}, err
		},
	}, deps)

	live, browse, install, send := newSwitchTools(deps)
	workspace := newToolsWorkspace(
		toolsPickerGroup{heading: "Split & rejoin", panes: []*fileToolPane{split, merge}},
		toolsPickerGroup{heading: "Apps & packages", panes: []*fileToolPane{newNROInspector(deps), compress, decompress}},
		toolsPickerGroup{heading: "Connected Switch", panes: []*fileToolPane{browse, install, send}},
	)
	return toolsTab{content: workspace, refreshKeys: compress.refresh, close: live.close}
}
