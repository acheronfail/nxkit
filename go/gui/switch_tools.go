package gui

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"runtime"
	"slices"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/acheronfail/nxkit/lib/switchlink"
)

// Release builds embed the companion. Plain Go builds can run without the Switch SDK.
var companionNRO []byte

type switchTools struct {
	session       *switchlink.Session
	installs      installQueue
	deps          toolsTabDependencies
	stop          chan struct{}
	render        []func(switchlink.Snapshot)
	snapshot      switchlink.Snapshot
	folderBrowser func(switchlink.Snapshot)
	connectMode   string
	pairAddress   string
	connectionErr string
	usbHelpShown  bool
}

func newSwitchTools(deps toolsTabDependencies) (*switchTools, *fileToolPane, *fileToolPane, *fileToolPane) {
	tools := &switchTools{connectMode: "USB", deps: deps, installs: installQueue{target: "sd"}}
	tools.render = append(tools.render, tools.jobPrompt())
	browse, install, sdCard := tools.browsePane(deps), tools.installPane(deps), tools.sdCardPane(deps)
	if runtime.GOOS == "linux" {
		tools.render = append(tools.render, tools.checkUSBAccess)
	}
	tools.update()
	return tools, browse, install, sdCard
}

const usbAccessCommands = `sudo tee /etc/udev/rules.d/70-nxkit-companion.rules >/dev/null <<'EOF'
SUBSYSTEM=="usb", ENV{DEVTYPE}=="usb_device", ATTR{idVendor}=="057e", ATTR{idProduct}=="3000", TAG+="uaccess"
EOF
sudo udevadm control --reload-rules`

func (t *switchTools) checkUSBAccess(s switchlink.Snapshot) {
	if s.Transport != "USB" {
		t.usbHelpShown = false
	} else if s.USBAccessDenied && !t.usbHelpShown {
		t.usbHelpShown = true
		showUSBAccessHelp()
	}
}

func showUSBAccessHelp() {
	commands := widget.NewLabel(usbAccessCommands)
	commands.TextStyle.Monospace = true
	commands.Wrapping = fyne.TextWrapBreak
	copyCommands := widget.NewButtonWithIcon("Copy commands", theme.ContentCopyIcon(), func() {
		fyne.CurrentApp().Clipboard().SetContent(usbAccessCommands)
	})
	body := container.NewVBox(
		toolText("Linux denied access to the Switch (057e:3000). On desktops with systemd-logind, run these commands once in a terminal to grant the active local user USB access."),
		commands, copyCommands,
		toolText("Unplug and reconnect the Switch with USB mode active in NXKit Companion. NXKit retries automatically."),
	)
	help := dialog.NewCustom("USB permission denied", "Close", container.NewVScroll(body), mainWindow)
	size := mainWindow.Canvas().Size()
	help.Resize(fyne.NewSize(min(600, size.Width-12), min(440, size.Height-12)))
	help.Show()
}

func (t *switchTools) update() {
	t.snapshot = switchlink.Snapshot{}
	if t.session != nil {
		t.snapshot = t.session.Snapshot()
		if t.snapshot.Closed {
			t.close()
			t.snapshot = switchlink.Snapshot{}
		}
	}
	t.installs.advance(t, t.deps)
	for _, render := range t.render {
		render(t.snapshot)
	}
	if t.folderBrowser != nil {
		t.folderBrowser(t.snapshot)
	}
}

func (t *switchTools) start(connect func() (*switchlink.Session, error), updateUI func(func())) error {
	if t.session != nil {
		return errors.New("disconnect the current Switch session first")
	}
	session, err := connect()
	if err != nil {
		return err
	}
	t.session = session
	t.connectionErr = ""
	stop := make(chan struct{})
	t.stop = stop
	t.update()
	go func() {
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				updateUI(func() {
					if t.session == session {
						t.update()
					}
				})
			}
		}
	}()
	return nil
}

func (t *switchTools) close() {
	if t.session != nil {
		close(t.stop)
		t.session.Close()
		t.session = nil
		t.stop = nil
	}
}

func setLabel(label *widget.Label, text string) {
	if label.Text != text {
		label.SetText(text)
	}
}

func setSwitchLabelsEnabled(enabled bool, labels ...*widget.Label) {
	importance := widget.LowImportance
	if enabled {
		importance = widget.MediumImportance
	}
	for _, label := range labels {
		if label.Importance != importance {
			label.Importance = importance
			label.Refresh()
		}
	}
}

func newSwitchTitleImage() *canvas.Image {
	icon := canvas.NewImageFromResource(theme.FileApplicationIcon())
	icon.FillMode = canvas.ImageFillContain
	icon.SetMinSize(fyne.NewSize(40, 40))
	return icon
}

func (t *switchTools) updateTitleImage(icon *canvas.Image, revision uint64, id string) {
	var artwork image.Image
	if t.session != nil {
		artwork = t.session.TitleIcon(revision, id)
	}
	resource := theme.FileApplicationIcon()
	if artwork != nil {
		resource = nil
	}
	if icon.Resource != resource || icon.Image != artwork {
		icon.Image = artwork
		icon.Resource = resource
		icon.Refresh()
	}
}

func rollbackDestination(plan switchlink.UpdateRollback) string {
	if plan.Keep.Kind == "Base" {
		return fmt.Sprintf("Removing v%d returns to the base game (v%d). No older update is installed.", plan.Remove.Version, plan.Keep.Version)
	}
	return fmt.Sprintf("Removing v%d returns to update v%d on %s.", plan.Remove.Version, plan.Keep.Version, plan.Keep.Storage)
}

func (t *switchTools) browsePane(deps toolsTabDependencies) *fileToolPane {
	pane := &fileToolPane{
		title: "Browse installed titles", description: "See base titles, updates, and DLC on the connected Switch.",
	}
	var all, filtered []switchlink.Title
	var revision, artworkRevision uint64
	var selected switchlink.Title
	detailsHeading := toolHeading("")
	details := toolText("")
	updateHint := toolText("Update NXKit Companion to delete installed titles.")
	remove := widget.NewButtonWithIcon("Delete title…", theme.DeleteIcon(), func() {
		title, session, shownRevision := selected, t.session, revision
		if title.ID == "" || session == nil {
			return
		}
		name := title.ID
		if title.Name != "" {
			name = title.Name + " (" + title.ID + ")"
		}
		message := "Delete " + name + " from this Switch? This removes its installed updates and DLC. Your save data will be kept."
		confirm := dialog.NewConfirm("Delete installed title?", message, func(ok bool) {
			if !ok || t.session != session {
				return
			}
			if err := session.DeleteTitle(shownRevision, title.ID); err != nil {
				showError(err)
				return
			}
			t.update()
		}, mainWindow)
		confirm.SetDismissText("Cancel")
		confirm.SetConfirmText("Delete title")
		confirm.SetConfirmImportance(widget.DangerImportance)
		confirm.Show()
	})
	remove.Importance = widget.DangerImportance
	rollbackHint := toolText("")
	rollback := widget.NewButton("Remove update…", func() {
		title, session, shownRevision := selected, t.session, revision
		plan, ok := title.RollbackPlan()
		if !ok || session == nil {
			return
		}
		name := title.ID
		if title.Name != "" {
			name = title.Name + " (" + title.ID + ")"
		}
		message := fmt.Sprintf("%s\n\n%s\n\nNXKit keeps the base game, DLC and saves. Back up your saves first. Older versions may not read newer saves.",
			name, rollbackDestination(plan))
		confirm := dialog.NewConfirm("Remove game update?", message, func(ok bool) {
			if !ok || session != t.session {
				return
			}
			if err := session.RollbackUpdate(shownRevision, title.ID, plan); err != nil {
				showError(err)
				return
			}
			t.update()
		}, mainWindow)
		confirm.SetDismissText("Cancel")
		confirm.SetConfirmText(fmt.Sprintf("Remove v%d", plan.Remove.Version))
		confirm.SetConfirmImportance(widget.DangerImportance)
		confirm.Show()
	})
	rollbackRow := switchFieldAction(rollbackHint, rollback)
	resetHint := toolText("")
	reset := widget.NewButton("Reset required version…", func() {
		title, session, shownRevision := selected, t.session, revision
		current, ok := title.InstalledVersion()
		if !ok || session == nil {
			return
		}
		name := title.Name
		if name == "" {
			name = title.ID
		}
		message := fmt.Sprintf("Match the required game version for %s to the installed version (v%d)?\n\nThis leaves game files, saves and system firmware unchanged. The game may still need a system update.", name, current.Version)
		confirm := dialog.NewConfirm("Reset required version?", message, func(ok bool) {
			if !ok || session != t.session {
				return
			}
			if err := session.ResetRequiredVersion(shownRevision, title.ID, current); err != nil {
				showError(err)
				return
			}
			t.update()
		}, mainWindow)
		confirm.SetDismissText("Cancel")
		confirm.SetConfirmText(fmt.Sprintf("Reset to v%d", current.Version))
		confirm.Show()
	})
	resetRow := switchFieldAction(resetHint, reset)
	selection := container.NewVBox(switchFieldAction(detailsHeading, remove), updateHint, details, rollbackRow, resetRow)
	selection.Hide()
	refreshSelection := func(s switchlink.Snapshot) {
		visible := selected.ID != "" && s.Connected
		changed := selection.Visible() != visible
		setToolVisible(selection, visible)
		plan, canRollback := selected.RollbackPlan()
		setToolVisible(rollbackRow, canRollback)
		setToolVisible(rollback, canRollback && s.Device.Rollback)
		ready := visible && !s.CatalogPending && s.CatalogWarning == "" && !s.Job.Active()
		setToolEnabled(rollback, ready && canRollback && s.Device.Rollback)
		current, canReset := selected.InstalledVersion()
		setToolVisible(resetRow, canReset && s.Device.LaunchReset)
		setToolVisible(reset, canReset && s.Device.LaunchReset)
		setToolEnabled(reset, ready && canReset && s.Device.LaunchReset)
		if canReset && s.Device.LaunchReset {
			setLabel(resetHint, fmt.Sprintf("Still asked for a game update? Match the required version to v%d.", current.Version))
		}
		if canRollback {
			hint := rollbackDestination(plan)
			if !s.Device.Rollback {
				hint = "Update NXKit Companion to 1.22 or later to remove only the update."
			} else if s.CatalogWarning != "" {
				hint = "Refresh the complete title list before removing an update."
			} else if !s.Device.LaunchReset {
				hint += " Update Companion to 1.23 for launch warnings and version reset."
			}
			setLabel(rollbackHint, hint)
		}
		setToolVisible(updateHint, !s.Device.Deletion)
		setToolVisible(remove, s.Device.Deletion)
		setToolEnabled(remove, visible && s.Device.Deletion && len(selected.Contents) != 0 && !s.CatalogPending && !s.Job.Active())
		if changed && pane.onLayout != nil {
			pane.onLayout()
		}
	}
	list := widget.NewList(
		func() int { return len(filtered) },
		func() fyne.CanvasObject {
			icon := newSwitchTitleImage()
			label := newPathLabel("")
			label.Selectable = false
			return container.New(layout.NewBorderLayout(nil, nil, icon, nil), icon, label)
		},
		func(id widget.ListItemID, item fyne.CanvasObject) {
			title := filtered[id]
			label := title.ID
			if title.Name != "" {
				label = title.Name + "  ·  " + label
			}
			row := item.(*fyne.Container)
			setLabel(row.Objects[1].(*widget.Label), label)
			t.updateTitleImage(row.Objects[0].(*canvas.Image), revision, title.ID)
		},
	)
	list.OnSelected = func(id widget.ListItemID) {
		title := filtered[id]
		selected = title
		heading := title.ID
		if title.Name != "" {
			heading = title.Name + " · " + heading
		}
		if title.Version != "" {
			heading += " · " + title.Version
		}
		setLabel(detailsHeading, heading)
		lines := make([]string, 0, len(title.Contents))
		for _, record := range title.Contents {
			lines = append(lines, fmt.Sprintf("%s · %s · %s · v%d",
				record.Kind, record.Storage, record.ID, record.Version))
		}
		details.SetText(strings.Join(lines, "\n"))
		refreshSelection(t.snapshot)
	}
	list.OnUnselected = func(widget.ListItemID) {
		selected = switchlink.Title{}
		refreshSelection(t.snapshot)
	}

	search := widget.NewEntry()
	search.SetPlaceHolder("Search name or title ID")
	filter := func(query string) {
		list.UnselectAll()
		needle := strings.ToLower(strings.TrimSpace(query))
		filtered = filtered[:0]
		for _, title := range all {
			if strings.Contains(strings.ToLower(title.Name), needle) || strings.Contains(title.ID, needle) {
				filtered = append(filtered, title)
			}
		}
		list.Refresh()
		list.ScrollToTop()
	}
	search.OnChanged = filter
	refresh := widget.NewButtonWithIcon("Refresh", theme.ViewRefreshIcon(), func() {
		if t.session != nil {
			t.session.RefreshCatalog()
			t.update()
		}
	})
	catalogStatus := toolText("")
	catalog, setCatalog := newActivityStatus(catalogStatus)
	listSpace := canvas.NewRectangle(color.Transparent)
	listSpace.SetMinSize(fyne.NewSize(1, 220))
	listBody := container.NewStack(listSpace, list)
	browser := switchControlPanel(
		switchFieldAction(search, refresh), catalog, listBody, selection,
	)
	deletionStatus := toolHeading("")
	deletionProgress, setDeletionProgress := newActivityStatus(deletionStatus)
	feedback := t.addJobFeedback(pane, func(action string) bool {
		return action == "delete" || action == "rollback" || action == "reset-version"
	},
		deletionProgress, func(s switchlink.Snapshot) {
			if s.Job.ID == 0 {
				setDeletionProgress("", false)
				return
			}
			_, _, deletionStatus.Importance = switchJobState(s.Job, s.Connected)
			message := "Deleting " + s.Job.Name + "…"
			switch {
			case !s.Connected:
				message = "Waiting for the Switch to confirm the result…"
			case s.Job.LaunchWarning != "":
				message = "Waiting for your choice…"
			case s.Job.Phase == "launch-warning":
				message = "Waiting for the Switch to confirm your choice…"
			case s.Job.Action == "reset-version":
				message = "Resetting required version for " + s.Job.Name + "…"
			case s.Job.Action == "rollback":
				message = "Removing update for " + s.Job.Name + "…"
			}
			if setDeletionProgress(message, s.Connected) && pane.onLayout != nil {
				pane.onLayout()
			}
		})
	body := container.New(layout.NewCustomPaddedVBoxLayout(panelGap), t.connection(deps, pane), feedback, browser)
	pane.toolDropTarget = newToolDropTarget(body, nil)
	pane.refresh = func() { t.update() }
	t.render = append(t.render, func(s switchlink.Snapshot) {
		setToolVisible(browser, s.Connected)
		setToolEnabled(search, s.Connected)
		setToolEnabled(refresh, s.Connected && !s.CatalogPending && !s.Job.Active())
		if revision != s.CatalogRevision {
			revision, all = s.CatalogRevision, slices.Clone(s.Titles)
			slices.SortStableFunc(all, func(a, b switchlink.Title) int {
				return strings.Compare(strings.ToLower(a.Name+a.ID), strings.ToLower(b.Name+b.ID))
			})
			filter(search.Text)
		} else if artworkRevision != s.ArtworkRevision {
			list.Refresh()
		}
		artworkRevision = s.ArtworkRevision
		message := fmt.Sprintf("%d installed titles", len(all))
		if !s.Connected {
			message = "Connect a Switch to browse installed titles."
			list.UnselectAll()
		} else if s.CatalogPending {
			message = "Reading installed titles…"
			if s.Job.Active() {
				message = "Catalog refresh will run after the current operation."
			}
		} else if s.CatalogWarning != "" {
			message += " · " + s.CatalogWarning
		}
		layoutChanged := setCatalog(message, s.Connected && s.CatalogPending && !s.Job.Active())
		setSwitchLabelsEnabled(s.Connected, catalogStatus)
		setToolVisible(listBody, s.Connected && revision != 0)
		refreshSelection(s)
		if layoutChanged && pane.onLayout != nil {
			pane.onLayout()
		}
	})
	return pane
}
