package gui

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
	"github.com/google/gousb"
	"github.com/stretchr/testify/require"
)

func TestRCMUSBAccessError(t *testing.T) {
	require.True(t, isRCMUSBAccessError(gousb.ErrorAccess))
	require.True(t, isRCMUSBAccessError(fmt.Errorf("opening RCM device: %w", gousb.ErrorAccess)))
	require.False(t, isRCMUSBAccessError(gousb.ErrorBusy))
	require.False(t, isRCMUSBAccessError(errors.New("permission denied")))
}

func TestRCMHelpOpensUSBSetup(t *testing.T) {
	useTabTestApp(t)
	state.PayloadDirectory = t.TempDir()
	tab := newPayloadInjectorView(func(string, []nativeFileFilter, func(string)) {})
	window := test.NewTempWindow(t, tab.content)
	window.Resize(fyne.NewSize(960, 720))
	previous := mainWindow
	mainWindow = window
	t.Cleanup(func() { mainWindow = previous })

	permissions := findButtonByText(t, tab.content, "USB permissions…")
	require.False(t, permissions.Visible())
	test.Tap(findButtonByText(t, tab.content, "RCM help"))
	require.True(t, permissions.Visible())
	test.Tap(permissions)
	popup, ok := window.Canvas().Overlays().Top().(*widget.PopUp)
	require.True(t, ok)
	require.NotNil(t, findButtonByText(t, popup.Content, "Set up udev"))
	test.Tap(findButtonByText(t, popup.Content, "Close"))
	test.Tap(findButtonByText(t, tab.content, "Hide RCM help"))
	require.False(t, permissions.Visible())
}

func TestRCMUSBSetupRule(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "70-nxkit-rcm.rules")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "udevadm"), []byte("#!/bin/sh\necho \"$@\"\n"), 0755))
	script := strings.Replace(rcmUSBSetupScript, "/etc/udev/rules.d/", dir+"/", 1)
	script = strings.ReplaceAll(script, "udevadm ", dir+"/udevadm ")
	run := func() (string, error) {
		out, err := exec.Command("/bin/sh", "-c", script).CombinedOutput()
		return string(out), err
	}
	for range 2 {
		out, err := run()
		require.NoError(t, err, out)
		require.Equal(t, "control --reload-rules\ntrigger --action=change --subsystem-match=usb --attr-match=idVendor=0955 --attr-match=idProduct=7321\n", out)
		data, err := os.ReadFile(file)
		require.NoError(t, err)
		require.Equal(t, `SUBSYSTEM=="usb", ENV{DEVTYPE}=="usb_device", ATTR{idVendor}=="0955", ATTR{idProduct}=="7321", TAG+="uaccess"`+"\n", string(data))
	}
	require.NoError(t, os.WriteFile(file, []byte("custom"), 0644))
	out, err := run()
	require.Error(t, err)
	require.Contains(t, out, "Review the existing")
	data, err := os.ReadFile(file)
	require.NoError(t, err)
	require.Equal(t, "custom", string(data))
}
