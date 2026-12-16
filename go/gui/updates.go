package gui

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/driver"
	"fyne.io/fyne/v2/widget"
	"github.com/acheronfail/nxkit/lib/updater"
)

const (
	autoUpdates = "updates.automatic"
	lastCheck   = "updates.lastCheck"
)

// Finite user operations block a restart. Directory and connection watchers
// run for the lifetime of a tab and are stopped by the normal shutdown path.
var activeTasks atomic.Int32

func runTask(work func()) {
	activeTasks.Add(1)
	go func() { defer activeTasks.Add(-1); work() }()
}

type updateControls struct {
	preferences fyne.Preferences
	check       *widget.Button
	busy        func() bool
	installing  bool
	apply       func()
}

func updateEnabled() bool {
	return packagedBuild == "true" && updater.Stable(packageVersion) && updater.PublicKey != ""
}

func updateDue(p fyne.Preferences, now time.Time) bool {
	if !updateEnabled() || !p.BoolWithFallback(autoUpdates, true) {
		return false
	}
	last, err := time.Parse(time.RFC3339, p.String(lastCheck))
	return err != nil || now.Before(last) || now.Sub(last) >= 24*time.Hour
}

func (u *updateControls) panel() fyne.CanvasObject {
	automatic := widget.NewCheck("Check for updates automatically", func(on bool) { u.preferences.SetBool(autoUpdates, on) })
	automatic.SetChecked(u.preferences.BoolWithFallback(autoUpdates, true))
	u.check = widget.NewButton("Check for updates", func() { u.lookup(false) })
	return newSectionPanel(container.NewVBox(newSectionHeading("Updates"), automatic, container.NewHBox(u.check)))
}

func (u *updateControls) lookup(background bool) {
	now := time.Now()
	if !updateEnabled() || u.check.Disabled() || (background && !updateDue(u.preferences, now)) {
		return
	}
	u.check.Disable()
	u.preferences.SetString(lastCheck, now.UTC().Format(time.RFC3339))
	go func() {
		release, err := updater.Check(context.Background(), packageVersion)
		fyne.Do(func() {
			u.check.Enable()
			if background && (!u.preferences.BoolWithFallback(autoUpdates, true) || err != nil || release == nil) {
				return
			}
			switch {
			case err != nil:
				updateError(err, updater.Releases+"/latest")
			case release == nil:
				dialog.ShowInformation("Updates", "NXKit is up to date.", mainWindow)
			default:
				content := container.NewVBox(widget.NewLabel("You’re running NXKit "+packageVersion+"."), container.NewHBox(
					widget.NewButton("Release notes", func() { showError(openExternalURL(release.Notes())) }),
					widget.NewButton("Download manually", func() { showError(openExternalURL(release.DownloadURL())) })))
				dialog.ShowCustomConfirm("NXKit "+release.Version+" is available", "Update and restart", "Remind me later", content, func(ok bool) {
					if ok {
						u.install(release)
					}
				}, mainWindow)
			}
		})
	}()
}

func updateError(err error, url string) {
	message := widget.NewLabel(err.Error())
	message.Wrapping = fyne.TextWrapWord
	d := dialog.NewCustom("Couldn’t update NXKit", "Close", container.NewVBox(message, widget.NewButton("Download manually", func() { showError(openExternalURL(url)) })), mainWindow)
	d.Resize(fyne.NewSize(440, 220))
	d.Show()
}

func (u *updateControls) install(release *updater.Release) {
	if u.installing {
		return
	}
	if u.busy() {
		dialog.ShowInformation("Update paused", "Finish active tasks and Switch transfers before starting the update.", mainWindow)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	u.installing = true
	u.check.Disable()
	progress := dialog.NewCustom("Updating NXKit", "Cancel", container.NewVBox(widget.NewLabel(fmt.Sprintf("Downloading and verifying NXKit %s…", release.Version)), widget.NewProgressBarInfinite()), mainWindow)
	progress.SetOnClosed(cancel)
	mainWindow.SetCloseIntercept(cancel)
	progress.Show()
	go func() {
		stage, err := release.Prepare(ctx)
		var finish func(bool)
		if err == nil {
			finish, err = stage.Start()
		}
		fyne.Do(func() {
			cancelled := ctx.Err() != nil
			progress.Hide()
			cancel()
			mainWindow.SetCloseIntercept(nil)
			if err == nil && !cancelled && !u.busy() {
				u.apply = func() { finish(true) }
				nxkitApp.Quit()
				return
			}
			if finish != nil {
				finish(false)
			} else if stage != nil {
				stage.Discard()
			}
			u.installing = false
			u.check.Enable()
			if !cancelled {
				if err == nil {
					err = errors.New("finish active tasks before restarting NXKit")
				}
				updateError(err, release.DownloadURL())
			}
		})
	}()
}

// Fyne can run its lifecycle callback even if OpenGL window creation failed.
// Do not commit an update until the OS has created the desktop window.
func updateWindowReady(w fyne.Window) bool {
	native, ok := w.(driver.NativeWindow)
	if !ok {
		return false
	}
	ready := false
	native.RunNative(func(ctx any) {
		switch window := ctx.(type) {
		case driver.WindowsWindowContext:
			ready = window.HWND != 0
		case driver.MacWindowContext:
			ready = window.NSWindow != 0
		case driver.X11WindowContext:
			ready = window.WindowHandle != 0
		case driver.WaylandWindowContext:
			ready = window.WaylandSurface != 0
		}
	})
	return ready
}
