package gui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCompanionUSBSetup(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "70-nxkit-companion.rules")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "udevadm"), []byte("#!/bin/sh\necho \"$@\"\n"), 0755))
	script := strings.Replace(usbSetupScript, "/etc/udev/rules.d/", dir+"/", 1)
	require.Contains(t, script, "file="+file)
	script = strings.ReplaceAll(script, "udevadm ", dir+"/udevadm ")
	require.NotContains(t, script, "\nudevadm ")
	run := func() (string, error) {
		out, err := exec.Command("/bin/sh", "-c", script).CombinedOutput()
		return string(out), err
	}
	for range 2 {
		out, err := run()
		require.NoError(t, err, out)
		require.Equal(t, "control --reload-rules\ntrigger --action=change --subsystem-match=usb --attr-match=idVendor=057e --attr-match=idProduct=3000\n", out)
		data, err := os.ReadFile(file)
		require.NoError(t, err)
		require.Equal(t, `SUBSYSTEM=="usb", ENV{DEVTYPE}=="usb_device", ATTR{idVendor}=="057e", ATTR{idProduct}=="3000", TAG+="uaccess"`+"\n", string(data))
	}
	require.NoError(t, os.WriteFile(file, []byte("custom"), 0644))
	out, err := run()
	require.Error(t, err)
	require.Contains(t, out, "Review the existing")
	data, err := os.ReadFile(file)
	require.NoError(t, err)
	require.Equal(t, "custom", string(data))
}

func TestCompanionUSBAuthentication(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	require.ErrorContains(t, setupCompanionUSB(), "pkexec is unavailable")
	for code, message := range map[string]string{"126": "cancelled", "127": "administrator approval", "1": "test failure", "0": ""} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "pkexec"), []byte("#!/bin/sh\necho 'test failure'\nexit "+code+"\n"), 0755))
		err := setupCompanionUSB()
		if message == "" {
			require.NoError(t, err)
		} else {
			require.ErrorContains(t, err, message)
		}
	}
}
