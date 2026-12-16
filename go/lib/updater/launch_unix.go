//go:build !windows

package updater

import "os/exec"

func launchCommand(exe, mode string) *exec.Cmd {
	return exec.Command(exe, mode)
}
