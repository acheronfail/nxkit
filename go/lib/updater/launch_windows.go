package updater

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// Keep the GUI visible but prevent a console even for a console-subsystem
// test build. No shell or script is involved in a restart.
func launchCommand(exe, mode string) *exec.Cmd {
	cmd := exec.Command(exe, mode)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	return cmd
}
