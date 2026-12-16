package updater

import (
	"debug/pe"
	"os"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsLaunch(t *testing.T) {
	for _, flag := range []string{ApplyFlag, RestartFlag, FailedFlag} {
		cmd := launchCommand("nxkit-windows-amd64.exe", flag)
		if cmd.SysProcAttr == nil || cmd.SysProcAttr.CreationFlags&windows.CREATE_NO_WINDOW == 0 {
			t.Fatalf("console creation was not suppressed for %s", flag)
		}
		if cmd.SysProcAttr.HideWindow {
			t.Fatalf("the application window must remain visible for %s", flag)
		}
	}
}

// CI supplies the packaged executable. Check the final PE header because
// external cgo linkers can silently ignore Go's -H=windowsgui.
func TestWindowsPackage(t *testing.T) {
	path := os.Getenv("NXKIT_TEST_WINDOWS_EXE")
	if path == "" {
		t.Skip("set NXKIT_TEST_WINDOWS_EXE to the packaged executable")
	}
	f, err := pe.Open(path)
	must(t, err)
	defer f.Close()
	header, ok := f.OptionalHeader.(*pe.OptionalHeader64)
	if !ok || header.Subsystem != pe.IMAGE_SUBSYSTEM_WINDOWS_GUI {
		t.Fatal("NXKit must use the Windows GUI subsystem")
	}
}
