package gui

import (
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/acheronfail/nxkit/lib/inject"
)

const (
	payloadDirectoryWatchInterval = 1 * time.Second
	payloadListMaxHeight          = 224
	payloadCheckingStatus         = "Checking for a Switch…"
)

var (
	//go:embed markdown/rcm-help.linux.md
	rcmHelpLinuxMarkdown string
	//go:embed markdown/rcm-help.windows.md
	rcmHelpWindowsMarkdown string
	//go:embed markdown/rcm-help.generic.md
	rcmHelpGenericMarkdown string
	//go:embed markdown/download-hekate.md
	downloadHekateMarkdown string
	//go:embed markdown/download-fusee.md
	downloadFuseeMarkdown string
	//go:embed markdown/download-dragonboot.md
	downloadDragonBootMarkdown string
)

type payloadDownloadOption struct {
	key         string
	displayName string
	link        string
	markdown    string
}

type payloadInjectorTab struct {
	content             fyne.CanvasObject
	reload              func()
	setConnectionStatus func(string, bool)
	watchMu             sync.Mutex
	watchStop           chan struct{}
}

var payloadDownloadOptions = []payloadDownloadOption{
	{
		key:         "hekate",
		displayName: "hekate_ctcaer.bin",
		link:        "https://github.com/CTCaer/hekate/releases/latest",
		markdown:    downloadHekateMarkdown,
	},
	{
		key:         "fusee",
		displayName: "fusee.bin",
		link:        "https://github.com/Atmosphere-NX/Atmosphere/releases/latest",
		markdown:    downloadFuseeMarkdown,
	},
	{
		key:         "dragonboot",
		displayName: "DragonBoot",
		link:        "https://gbatemp.net/threads/dragonboot-for-atmosphere-generic-rcm-tools.581600/#post-9571750",
		markdown:    downloadDragonBootMarkdown,
	},
	{
		key:         "tegraExplorer",
		displayName: "tegraexplorer.bin",
		link:        "https://github.com/suchmememanyskill/TegraExplorer/releases/latest",
	},
}

func getPayloads() ([]string, error) {
	if err := os.MkdirAll(state.PayloadDirectory, 0o755); err != nil {
		return nil, err
	}
	files, err := os.ReadDir(state.PayloadDirectory)
	if err != nil {
		return nil, err
	}

	var payloads []string
	for _, file := range files {
		if !file.IsDir() && isPayloadFile(file.Name()) {
			payloads = append(payloads, filepath.Join(state.PayloadDirectory, file.Name()))
		}
	}

	return payloads, nil
}

func PayloadInjectorTab() fyne.CanvasObject {
	return newPayloadInjectorTab().content
}

func newPayloadInjectorTab() *payloadInjectorTab {
	return newPayloadInjectorView(chooseNativeFile)
}

func newPayloadInjectorView(chooseFile func(string, []nativeFileFilter, func(string))) *payloadInjectorTab {
	var reloadPaths func()
	var content *fyne.Container
	connectionLabel := widget.NewLabelWithStyle(payloadCheckingStatus, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	connection, setConnectionStatus := newActivityStatus(connectionLabel)
	addPayload := func() {
		chooseFile("Add a payload", []nativeFileFilter{
			extensionFilter("Payload files", ".bin"),
		}, func(path string) {
			if !isPayloadFile(path) {
				showError(fmt.Errorf("choose a .bin payload file"))
				return
			}
			runAsync(nil, func() error {
				return copyPayloadFile(path, state.PayloadDirectory)
			}, reloadPaths)
		})
	}
	emptyMessage := toolHeading("No payloads yet")
	emptyAdd := widget.NewButtonWithIcon("Add payload…", theme.ContentAddIcon(), addPayload)
	emptyAdd.Importance = widget.HighImportance
	emptyState := container.NewVBox(emptyMessage, container.NewHBox(emptyAdd))
	listAdd := widget.NewButton("Add payload…", addPayload)
	listAdd.Hide()
	output := newPayloadOutput()
	output.Hide()

	payloadRows := container.New(layout.NewCustomPaddedVBoxLayout(0))
	payloadList, payloadListFrame := newFileList(payloadRows)
	payloadListContent := container.NewStack(payloadListFrame)

	reloadPaths = func() {
		payloadPaths, err := getPayloads()
		if err != nil {
			showError(err)
			return
		}

		if len(payloadPaths) > 0 {
			rows := make([]fyne.CanvasObject, 0, len(payloadPaths))
			for i, payloadPath := range payloadPaths {
				rows = append(rows, newPayloadListRow(payloadPath, i%2 != 0, output))
			}
			payloadRows.Objects = rows
			payloadRows.Refresh()
			payloadList.SetMinSize(fyne.NewSize(0, min(payloadRows.MinSize().Height, payloadListMaxHeight)))
			payloadListContent.Objects = []fyne.CanvasObject{payloadListFrame}
			listAdd.Show()
		} else {
			payloadRows.Objects = nil
			payloadRows.Refresh()
			payloadListContent.Objects = []fyne.CanvasObject{emptyState}
			listAdd.Hide()
		}
		content.Refresh()
	}

	payloadSelectOptions := make([]string, 0, len(payloadDownloadOptions))
	payloadByDisplayName := make(map[string]payloadDownloadOption, len(payloadDownloadOptions))
	for _, option := range payloadDownloadOptions {
		payloadSelectOptions = append(payloadSelectOptions, option.displayName)
		payloadByDisplayName[option.displayName] = option
	}

	downloadDetails := widget.NewRichTextFromMarkdown("")
	downloadDetails.Wrapping = fyne.TextWrapWord
	downloadDetails.Hide()
	payloadSelect := widget.NewSelect(payloadSelectOptions, nil)
	payloadSelect.PlaceHolder = "Choose a payload"
	openPayloadLink := widget.NewButton("Open download page", func() {
		if option, ok := payloadByDisplayName[payloadSelect.Selected]; ok {
			showError(openExternalURL(option.link))
		}
	})
	openPayloadLink.Disable()
	payloadSelect.OnChanged = func(displayName string) {
		option, ok := payloadByDisplayName[displayName]
		if !ok {
			openPayloadLink.Disable()
			downloadDetails.Hide()
		} else {
			openPayloadLink.Enable()
			downloadDetails.ParseMarkdown(option.markdown)
			if option.markdown != "" {
				downloadDetails.Show()
			} else {
				downloadDetails.Hide()
			}
		}
		content.Refresh()
	}

	helpMarkdown := widget.NewRichTextFromMarkdown(payloadHelpMarkdown())
	helpMarkdown.Wrapping = fyne.TextWrapWord
	helpMarkdown.Hide()
	helpButton := widget.NewButton("RCM help", nil)
	helpActions := container.NewHBox(helpButton)
	var usbPermissions *widget.Button
	if runtime.GOOS == "linux" {
		usbPermissions = widget.NewButton("USB permissions…", showRCMUSBAccessHelp)
		usbPermissions.Hide()
		helpActions.Add(usbPermissions)
	}
	helpButton.OnTapped = func() {
		if helpMarkdown.Visible() {
			helpMarkdown.Hide()
			helpButton.SetText("RCM help")
			if usbPermissions != nil {
				usbPermissions.Hide()
			}
		} else {
			helpMarkdown.Show()
			helpButton.SetText("Hide RCM help")
			if usbPermissions != nil {
				usbPermissions.Show()
			}
		}
		content.Refresh()
	}

	openFolder := widget.NewButton("Open payload folder", func() {
		showError(openPath(state.PayloadDirectory))
	})
	payloadListPanel := newSectionPanel(container.New(layout.NewCustomPaddedVBoxLayout(controlGap),
		container.NewBorder(nil, nil, nil, container.NewHBox(listAdd, openFolder),
			newSectionHeading("Available payloads")),
		connection,
		payloadListContent,
	))
	downloads := newSectionPanel(container.New(layout.NewCustomPaddedVBoxLayout(controlGap),
		newSectionHeading("Downloads"),
		container.New(layout.NewCustomPaddedHBoxLayout(controlGap), payloadSelect, openPayloadLink),
		downloadDetails,
	))
	content = container.New(layout.NewCustomPaddedVBoxLayout(panelGap),
		payloadListPanel,
		output,
		downloads,
		container.NewVBox(helpActions, helpMarkdown),
	)
	reloadPaths()
	nxkitApp.Lifecycle().SetOnEnteredForeground(reloadPaths)
	return &payloadInjectorTab{
		content: content,
		reload:  reloadPaths,
		setConnectionStatus: func(message string, busy bool) {
			if setConnectionStatus(message, busy) {
				content.Refresh()
			}
		},
	}
}

func (t *payloadInjectorTab) startWatching() {
	t.watchMu.Lock()
	defer t.watchMu.Unlock()

	if t.watchStop != nil {
		return
	}
	t.reload()
	t.setConnectionStatus(payloadCheckingStatus, true)
	stop := make(chan struct{})
	t.watchStop = stop
	update := func(f func()) {
		fyne.Do(func() {
			select {
			case <-stop:
			default:
				f()
			}
		})
	}
	go watchPayloadDirectory(stop, func() { update(t.reload) })
	go watchPayloadConnection(stop, func(status string) {
		update(func() { t.setConnectionStatus(status, false) })
	})
}

func (t *payloadInjectorTab) stopWatching() {
	t.watchMu.Lock()
	defer t.watchMu.Unlock()

	if t.watchStop == nil {
		return
	}
	close(t.watchStop)
	t.watchStop = nil
}

func watchPayloadDirectory(stop <-chan struct{}, onChanged func()) {
	lastSnapshot, err := payloadDirectorySnapshot()
	if err != nil {
		lastSnapshot = ""
	}

	ticker := time.NewTicker(payloadDirectoryWatchInterval)
	defer ticker.Stop()

	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			nextSnapshot, err := payloadDirectorySnapshot()
			if err != nil {
				continue
			}
			if nextSnapshot == lastSnapshot {
				continue
			}
			lastSnapshot = nextSnapshot
			onChanged()
		}
	}
}

func payloadDirectorySnapshot() (string, error) {
	if err := os.MkdirAll(state.PayloadDirectory, 0o755); err != nil {
		return "", err
	}

	files, err := os.ReadDir(state.PayloadDirectory)
	if err != nil {
		return "", err
	}

	var snapshot strings.Builder
	for _, file := range files {
		if file.IsDir() || !isPayloadFile(file.Name()) {
			continue
		}
		info, err := file.Info()
		if err != nil {
			continue
		}
		fmt.Fprintf(&snapshot, "%s\x00%d\x00%d\n", file.Name(), info.Size(), info.ModTime().UnixNano())
	}

	return snapshot.String(), nil
}

func newPayloadListRow(payloadPath string, striped bool, output *payloadOutput) fyne.CanvasObject {
	basename := filepath.Base(payloadPath)
	action := widget.NewButton("Inject", func() {
		output.Show()
		output.SetText(fmt.Sprintf("Injecting %s...\n", basename))
		runTask(func() {
			err := inject.Inject(payloadPath)
			fyne.Do(func() {
				if err == nil {
					output.SetText(output.Text + "Payload sent. Check the Switch for boot.\n")
					return
				}
				output.SetText(output.Text + err.Error() + "\n")
				if isRCMUSBAccessError(err) {
					showRCMUSBAccessHelp()
				} else {
					showError(err)
				}
			})
		})
	})
	row := newFileRowContent(basename, theme.FileIcon(), action)
	if !striped {
		return row
	}
	stripe := newPanelBackground(fileListStripeColor, "")
	stripe.cornerRadius = fileRowRadius
	return container.NewStack(stripe, row)
}

func payloadHelpMarkdown() string {
	switch runtime.GOOS {
	case "windows":
		return rcmHelpWindowsMarkdown
	case "linux":
		return rcmHelpLinuxMarkdown
	default:
		return rcmHelpGenericMarkdown
	}
}

func isPayloadFile(path string) bool {
	return strings.EqualFold(filepath.Ext(path), ".bin")
}

func copyPayloadFile(path, directory string) error {
	if !isPayloadFile(path) {
		return fmt.Errorf("choose a .bin payload file")
	}
	input, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	target := filepath.Join(directory, filepath.Base(path))
	ext := filepath.Ext(target)
	base := strings.TrimSuffix(target, ext)
	for i := 0; ; i++ {
		if i > 0 {
			target = fmt.Sprintf("%s.copy_%d%s", base, i, ext)
		}
		file, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return err
		}
		_, writeErr := file.Write(input)
		if err := errors.Join(writeErr, file.Close()); err != nil {
			_ = os.Remove(target)
			return err
		}
		return nil
	}
}
