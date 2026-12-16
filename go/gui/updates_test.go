package gui

import (
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/driver"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
	"github.com/acheronfail/nxkit/lib/updater"
	"github.com/stretchr/testify/require"
)

func TestUpdatePreferences(t *testing.T) {
	useTabTestApp(t)
	originalBuild, originalVersion, originalKey := packagedBuild, packageVersion, updater.PublicKey
	t.Cleanup(func() { packagedBuild, packageVersion, updater.PublicKey = originalBuild, originalVersion, originalKey })
	p := nxkitApp.Preferences()
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct{ build, version, key string }{
		{"false", "1.0.0", "key"}, {"true", "1.0.0-dev-abc", "key"}, {"true", "0.0.0", "key"}, {"true", "1.0.0", ""},
	} {
		packagedBuild, packageVersion, updater.PublicKey = tc.build, tc.version, tc.key
		require.False(t, updateDue(p, now))
	}
	packagedBuild, packageVersion, updater.PublicKey = "true", "1.0.0", "key"
	require.True(t, updateDue(p, now))
	p.SetString(lastCheck, now.Format(time.RFC3339))
	require.False(t, updateDue(p, now.Add(24*time.Hour-time.Second)))
	require.True(t, updateDue(p, now.Add(24*time.Hour)))
	require.True(t, updateDue(p, now.Add(-time.Hour)))
	p.SetString(lastCheck, "invalid")
	require.True(t, updateDue(p, now))
	state.updates = &updateControls{preferences: p}
	tab := SettingsTab()
	var automatic *widget.Check
	visitTabWidgets(tab, func(o fyne.CanvasObject) {
		if c, ok := o.(*widget.Check); ok && c.Text == "Check for updates automatically" {
			automatic = c
		}
	})
	require.NotNil(t, automatic)
	require.True(t, automatic.Checked)
	test.Tap(automatic)
	require.False(t, updateDue(p, now))
	require.False(t, findButtonByText(t, tab, "Check for updates").Disabled())
	state.updates.lookup(true)
	require.Equal(t, "invalid", p.String(lastCheck), "disabled automatic check must not run")
	test.Tap(automatic)
	require.True(t, updateDue(p, now))
}

func TestUpdateBlockedByRunningTask(t *testing.T) {
	useTabTestApp(t)
	old := mainWindow
	mainWindow = test.NewTempWindow(t, widget.NewLabel("test"))
	t.Cleanup(func() { mainWindow = old })
	done := make(chan struct{})
	runTask(func() { <-done })
	u := &updateControls{busy: func() bool { return activeTasks.Load() != 0 }}
	require.True(t, u.busy())
	u.install(&updater.Release{})
	require.False(t, u.installing)
	require.Nil(t, u.apply)
	close(done)
	require.Eventually(t, func() bool { return !u.busy() }, time.Second, time.Millisecond)
}

type testNativeWindow struct {
	fyne.Window
	ctx any
}

func (w testNativeWindow) RunNative(f func(any)) { f(w.ctx) }

func TestUpdateRequiresNativeWindow(t *testing.T) {
	for _, ctx := range []any{driver.WindowsWindowContext{}, driver.MacWindowContext{}, driver.X11WindowContext{}, driver.WaylandWindowContext{}, driver.UnknownContext{}} {
		require.False(t, updateWindowReady(testNativeWindow{ctx: ctx}))
	}
	for _, ctx := range []any{driver.WindowsWindowContext{HWND: 1}, driver.MacWindowContext{NSWindow: 1}, driver.X11WindowContext{WindowHandle: 1}, driver.WaylandWindowContext{WaylandSurface: 1}} {
		require.True(t, updateWindowReady(testNativeWindow{ctx: ctx}))
	}
}
