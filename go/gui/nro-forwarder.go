package gui

import (
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/acheronfail/nxkit/lib/hacbrewpack"
)

const (
	forwarderApplicationMode = "Application"
	forwarderRetroArchMode   = "RetroArch ROM"
	forwarderPreviewSize     = 96
	// The forwarder has fixed-size buffers for the launch path and arguments.
	forwarderPathBytes = 512
	forwarderArgsBytes = 2048
)

type forwarderTabDependencies struct {
	chooseFile   func(string, []nativeFileFilter, func(string))
	saveFile     func(string, string, []nativeFileFilter, func(string, error))
	build        func(hacbrewpack.Options) error
	updateUI     func(func())
	openSettings func()
	reveal       func(string) error
}

func defaultForwarderDependencies() forwarderTabDependencies {
	return forwarderTabDependencies{
		chooseFile: chooseNativeFile,
		saveFile: func(title, name string, filters []nativeFileFilter, done func(string, error)) {
			runTask(func() {
				path, _, err := nativeSaveFile(title, name, filters)
				fyne.Do(func() { done(path, err) })
			})
		},
		build:    hacbrewpack.BuildForwarderNSP,
		updateUI: fyne.Do,
		reveal:   revealPath,
	}
}

type forwarderTab struct {
	content     fyne.CanvasObject
	refreshKeys func()
	useNRO      func(nroInspection) bool
}

func NroForwarderTab() fyne.CanvasObject {
	return newForwarderTab(defaultForwarderDependencies()).content
}

func newForwarderTab(deps forwarderTabDependencies) forwarderTab {
	id := widget.NewEntry()
	id.TextStyle.Monospace = true
	id.SetPlaceHolder("16 hexadecimal digits")
	if generated, err := generateTitleID(); err == nil {
		id.SetText(generated)
	}
	title := widget.NewEntry()
	title.SetPlaceHolder("NX Shell")
	publisher := widget.NewEntry()
	publisher.SetPlaceHolder("joel16")
	nroPath := widget.NewEntry()
	nroPath.TextStyle.Monospace = true
	romPath := widget.NewEntry()
	romPath.TextStyle.Monospace = true
	romPath.SetPlaceHolder("/roms/nes/game.zip")
	romPathLabel := widget.NewLabel("ROM on SD card")
	romPathLabel.Hide()
	romPath.Hide()

	var localIcon image.Image
	iconPreview := canvas.NewImageFromImage(nil)
	iconPreview.FillMode = canvas.ImageFillContain
	iconPreview.Hide()
	iconPlaceholder := container.NewCenter(widget.NewIcon(theme.FileImageIcon()))
	iconPreviewBox := container.NewGridWrap(fyne.NewSquareSize(forwarderPreviewSize),
		container.NewStack(newPanelBorder(), iconPlaceholder, iconPreview))
	iconSource := widget.NewLabel("Choose a PNG, JPEG or NRO file.")
	iconSource.Wrapping = fyne.TextWrapWord

	status, updateStatus := newActivityStatus(toolText(""))
	var body *fyne.Container
	saving := false
	setStatus := func(message string) {
		updateStatus(message, false)
		body.Refresh()
	}
	var savedPath string
	// Success keeps the output available even if opening its folder fails.
	showOutput := widget.NewButtonWithIcon("Show output", theme.FolderOpenIcon(), func() {
		if err := deps.reveal(savedPath); err != nil {
			setStatus("Couldn’t show the NSP. " + err.Error())
		}
	})
	showOutput.Hide()

	clearIcon := widget.NewButton("Clear icon", nil)
	clearIcon.OnTapped = func() {
		localIcon = nil
		iconPreview.Image = nil
		iconPreview.Hide()
		iconPlaceholder.Show()
		iconSource.TextStyle.Monospace = false
		iconSource.SetText("Choose a PNG, JPEG or NRO file.")
		clearIcon.Hide()
		body.Refresh()
	}
	clearIcon.Importance = widget.LowImportance
	clearIcon.Hide()
	setIcon := func(img image.Image, name string) {
		localIcon = img
		iconPreview.Image = img
		iconPreview.Show()
		iconPreview.Refresh()
		iconPlaceholder.Hide()
		iconSource.TextStyle.Monospace = true
		iconSource.SetText(name)
		clearIcon.Show()
	}
	chooseIcon := widget.NewButtonWithIcon("Choose icon…", theme.FileImageIcon(), func() {
		deps.chooseFile("Choose a local image or NRO", []nativeFileFilter{
			extensionFilter("Images and NRO files", ".jpg", ".jpeg", ".png", ".nro"),
		}, func(path string) {
			img, err := loadForwarderIcon(path)
			if err != nil {
				setStatus("Couldn’t use the selected icon. " + err.Error())
				return
			}
			setIcon(img, filepath.Base(path))
			setStatus("")
		})
	})
	iconControls := container.New(layout.NewCustomPaddedVBoxLayout(controlGap),
		iconSource, container.New(layout.NewCustomPaddedHBoxLayout(controlGap), chooseIcon, clearIcon),
	)
	iconForm := container.NewBorder(nil, nil, iconPreviewBox, nil, iconControls)

	regenerate := widget.NewButtonWithIcon("New ID", theme.ViewRefreshIcon(), func() {
		generated, err := generateTitleID()
		if err != nil {
			setStatus("Couldn’t generate an app ID. " + err.Error())
			return
		}
		id.SetText(generated)
	})

	mode := forwarderApplicationMode
	applicationSelection := newPanelBackground(panelSelectionColor, theme.ColorNamePrimary)
	retroArchSelection := newPanelBackground(panelSelectionColor, theme.ColorNamePrimary)
	setMode := func(value string) {
		mode = value
		retroArch := mode == forwarderRetroArchMode
		setToolVisible(romPathLabel, retroArch)
		setToolVisible(romPath, retroArch)
		setToolVisible(applicationSelection, !retroArch)
		setToolVisible(retroArchSelection, retroArch)
		if retroArch {
			nroPath.SetPlaceHolder("/retroarch/cores/core_libretro_libnx.nro")
		} else {
			nroPath.SetPlaceHolder("/switch/NX-Shell.nro")
		}
		if body != nil {
			if !saving && !showOutput.Visible() {
				setStatus("")
			} else {
				body.Refresh()
			}
		}
	}
	applicationMode := widget.NewButton(forwarderApplicationMode, func() { setMode(forwarderApplicationMode) })
	applicationMode.Importance = widget.LowImportance
	retroArchMode := widget.NewButton(forwarderRetroArchMode, func() { setMode(forwarderRetroArchMode) })
	retroArchMode.Importance = widget.LowImportance
	setMode(mode)

	generate := widget.NewButton("Generate NSP…", nil)
	generate.Importance = widget.HighImportance
	keysAvailable := func() bool { return state.Keys != nil && state.KeysPath != "" }
	reading := false
	fill := widget.NewButtonWithIcon("Fill from NRO…", theme.FileApplicationIcon(), nil)
	refreshGenerate := func() {
		setToolEnabled(generate, !reading && !saving && keysAvailable())
		setToolEnabled(fill, !reading && !saving)
	}
	fill.OnTapped = func() {
		deps.chooseFile("Fill empty fields from an NRO", []nativeFileFilter{extensionFilter("Homebrew apps", ".nro")}, func(path string) {
			if reading || saving {
				return
			}
			reading = true
			refreshGenerate()
			updateStatus("Reading "+filepath.Base(path)+"…", true)
			body.Refresh()
			runTask(func() {
				info, err := inspectNRO(path)
				deps.updateUI(func() {
					reading = false
					refreshGenerate()
					if err != nil {
						setStatus("Couldn’t read the NRO. " + err.Error())
						return
					}
					// Keep edits made before or during the read, including the SD path.
					changed := false
					if title.Text == "" && info.title != "" {
						title.SetText(info.title)
						changed = true
					}
					if publisher.Text == "" && info.author != "" {
						publisher.SetText(info.author)
						changed = true
					}
					if localIcon == nil && info.icon != nil {
						setIcon(info.icon, filepath.Base(path))
						changed = true
					}
					switch {
					case !changed:
						setStatus("No empty fields could be filled from this NRO.")
					case nroPath.Text == "":
						setStatus("Enter the NRO path on the Switch SD card.")
						if c := fyne.CurrentApp().Driver().CanvasForObject(nroPath); c != nil {
							c.Focus(nroPath)
						}
					default:
						setStatus("Filled missing app details from " + filepath.Base(path) + ".")
					}
				})
			})
		})
	}
	keyMessage := widget.NewLabel("Choose prod.keys in Settings to generate an NSP.")
	keyMessage.Wrapping = fyne.TextWrapWord
	keyControls := fyne.CanvasObject(keyMessage)
	if deps.openSettings != nil {
		openSettings := widget.NewButton("Open Settings", deps.openSettings)
		openSettings.Importance = widget.HighImportance
		keyControls = container.NewBorder(nil, nil, nil, container.NewCenter(openSettings), keyMessage)
	}
	keyHelp := newSectionPanel(keyControls)
	refreshKeys := func() {
		keyMessage.SetText("Choose prod.keys in Settings to generate an NSP.")
		setToolVisible(keyHelp, !keysAvailable())
		refreshGenerate()
		if body != nil {
			body.Refresh()
		}
	}
	refreshKeys()

	invalid := func(field *widget.Entry, message string) {
		setStatus(message)
		if field != nil {
			if c := fyne.CurrentApp().Driver().CanvasForObject(field); c != nil {
				c.Focus(field)
			}
		}
	}
	validate := func() (hacbrewpack.Options, bool) {
		opt := hacbrewpack.Options{
			KeysPath:        state.KeysPath,
			TitleName:       strings.TrimSpace(title.Text),
			TitlePublisher:  strings.TrimSpace(publisher.Text),
			NoPatchNACPLogo: true,
			RandomPSS:       state.Options.RandomPSS,
		}
		if opt.KeysPath == "" || state.Keys == nil {
			refreshKeys()
			return opt, false
		}
		if err := opt.ValidateKeys(); err != nil {
			keyMessage.SetText("Choose a prod.keys file that supports NSP forwarders.")
			keyHelp.Show()
			setStatus(err.Error())
			return opt, false
		}
		refreshKeys()
		hexID := strings.TrimSpace(id.Text)
		titleID, err := strconv.ParseUint(hexID, 16, 64)
		if len(hexID) != 16 || err != nil || titleID == 0 {
			invalid(id, "Enter an app ID with 16 hexadecimal digits, or choose New ID.")
			return opt, false
		}
		opt.TitleID = titleID
		if opt.TitleName == "" {
			invalid(title, "Enter an app title.")
			return opt, false
		}
		if len(opt.TitleName) > 511 {
			invalid(title, "Shorten the app title to 511 bytes or fewer.")
			return opt, false
		}
		if opt.TitlePublisher == "" {
			invalid(publisher, "Enter a publisher.")
			return opt, false
		}
		if len(opt.TitlePublisher) > 255 {
			invalid(publisher, "Shorten the publisher name to 255 bytes or fewer.")
			return opt, false
		}
		opt.NROPath, err = forwarderSDPath(nroPath.Text)
		if err != nil || !strings.EqualFold(filepath.Ext(opt.NROPath), ".nro") {
			invalid(nroPath, "Enter the path to an .nro file on the Switch SD card.")
			return opt, false
		}
		if len(opt.NROPath) >= forwarderPathBytes {
			invalid(nroPath, "Shorten the path to the NRO on the Switch SD card.")
			return opt, false
		}
		if mode == forwarderRetroArchMode {
			rom, err := forwarderSDPath(romPath.Text)
			if err != nil {
				invalid(romPath, "Enter the path to the ROM on the Switch SD card.")
				return opt, false
			}
			// The forwarder stores both paths separated by a space and ending in NUL.
			if len(opt.NROPath)+len(rom)+2 > forwarderArgsBytes {
				invalid(romPath, "Shorten the paths to the NRO and ROM on the Switch SD card.")
				return opt, false
			}
			opt.NROArgv = []string{rom}
		}
		if localIcon == nil {
			setStatus("Choose a home menu icon.")
			if c := fyne.CurrentApp().Driver().CanvasForObject(chooseIcon); c != nil {
				c.Focus(chooseIcon)
			}
			return opt, false
		}
		return opt, true
	}

	generate.OnTapped = func() {
		setStatus("")
		opt, ok := validate()
		if !ok {
			return
		}

		icon := localIcon
		filename := strings.NewReplacer("/", "_", "\\", "_", ":", "_", "*", "_",
			"?", "_", "\"", "_", "<", "_", ">", "_", "|", "_").Replace(opt.TitleName) + ".nsp"
		if len(filename) > 255 {
			filename = fmt.Sprintf("%016x.nsp", opt.TitleID)
		}
		saving = true
		refreshGenerate()
		finish := func() {
			saving = false
			refreshGenerate()
		}
		deps.saveFile("Save NSP", filename, []nativeFileFilter{
			extensionFilter("NSP packages", ".nsp"),
		}, func(outPath string, err error) {
			switch {
			case err != nil:
				setStatus("Couldn’t choose a save location. " + err.Error())
				finish()
				return
			case outPath == "":
				finish()
				return
			}
			showOutput.Hide()
			updateStatus("Generating "+filepath.Base(outPath)+"…", true)
			body.Refresh()
			opt.OutPath = outPath
			runTask(func() {
				path, cleanup, err := writeForwarderIcon(icon)
				if err == nil {
					defer cleanup()
					opt.IconPath = path
					err = deps.build(opt)
				}
				deps.updateUI(func() {
					finish()
					if err != nil {
						setStatus("Couldn’t generate the NSP. " + err.Error())
						return
					}
					savedPath = outPath
					showOutput.Show()
					setStatus("Saved " + outPath)
				})
			})
		})
	}

	form := container.New(layout.NewFormLayout(),
		widget.NewLabel("App title"), title,
		widget.NewLabel("Publisher"), publisher,
		widget.NewLabel("NRO on SD card"), nroPath,
		romPathLabel, romPath,
		widget.NewLabel("App ID"), container.NewBorder(nil, nil, nil, regenerate, id),
	)
	modeControls := container.NewGridWithColumns(2,
		container.NewStack(applicationSelection, applicationMode),
		container.NewStack(retroArchSelection, retroArchMode),
	)
	details := newSectionPanel(container.New(layout.NewCustomPaddedVBoxLayout(controlGap),
		switchFieldAction(newSectionHeading("Forwarder details"), fill), modeControls, subtleRule(), form,
	))
	iconPanel := newSectionPanel(container.New(layout.NewCustomPaddedVBoxLayout(controlGap),
		newSectionHeading("Home menu icon"), iconForm,
	))
	body = container.New(layout.NewCustomPaddedVBoxLayout(panelGap),
		keyHelp, details, iconPanel, status,
		container.New(layout.NewCustomPaddedHBoxLayout(controlGap), generate, showOutput),
	)
	useNRO := func(info nroInspection) bool {
		if saving || reading {
			return false
		}
		setMode(forwarderApplicationMode)
		title.SetText(info.title)
		publisher.SetText(info.author)
		nroPath.SetText("")
		if info.icon == nil {
			clearIcon.OnTapped()
		} else {
			setIcon(info.icon, filepath.Base(info.path))
		}
		setStatus("Enter the NRO path on the Switch SD card.")
		return true
	}
	return forwarderTab{content: body, refreshKeys: refreshKeys, useNRO: useNRO}
}

func forwarderSDPath(value string) (string, error) {
	path := cleanSwitchPath(value)
	if path == "" || path == "/" || strings.HasSuffix(path, "/") || strings.ContainsAny(path, "\\:\x00\r\n") {
		return "", errors.New("choose a file path on the Switch SD card")
	}
	return "sdmc:" + path, nil
}

func loadForwarderIcon(path string) (image.Image, error) {
	if strings.EqualFold(filepath.Ext(path), ".nro") {
		extracted, cleanup, err := extractNROIcon(path)
		if err != nil {
			return nil, err
		}
		defer cleanup()
		path = extracted
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	img, _, err := image.Decode(file)
	return img, err
}

func writeForwarderIcon(img image.Image) (string, func(), error) {
	tmp, err := os.CreateTemp("", "nxkit-icon-*.jpg")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { _ = os.Remove(tmp.Name()) }
	writeErr := jpeg.Encode(tmp, img, &jpeg.Options{Quality: 90})
	if err := errors.Join(writeErr, tmp.Close()); err != nil {
		cleanup()
		return "", nil, err
	}
	return tmp.Name(), cleanup, nil
}
