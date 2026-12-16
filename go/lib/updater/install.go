package updater

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

const (
	ApplyFlag   = "--apply-update"
	RestartFlag = "--updated"
	FailedFlag  = "--update-failed"
)

// Start checks that the staged helper actually runs before asking the GUI to
// quit. Call the returned function after the event loop has stopped.
func (s *Stage) Start() (func(bool), error) {
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	cmd := launchCommand(filepath.Join(s.dir, s.executable), ApplyFlag)
	cmd.Stdin = reader
	if err = startAndWait(cmd, 30*time.Second); err != nil {
		writer.Close()
		return nil, err
	}
	return func(apply bool) {
		if apply {
			writer.Write([]byte{1})
		}
		writer.Close()
		if !apply && runtime.GOOS == "windows" {
			go cleanupWindows()
		}
	}, nil
}

func startAndWait(cmd *exec.Cmd, timeout time.Duration) error {
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	defer r.Close()
	cmd.Stdout = w
	err = cmd.Start()
	w.Close()
	if err != nil {
		return err
	}
	ready := make(chan bool, 1)
	go func() { ready <- readSignal(r) }()
	select {
	case ok := <-ready:
		if ok {
			return cmd.Process.Release()
		}
	case <-time.After(timeout):
	}
	cmd.Process.Kill()
	cmd.Wait()
	return errors.New("NXKit did not confirm startup")
}

func readSignal(r io.Reader) bool {
	var b [1]byte
	_, err := io.ReadFull(r, b[:])
	return err == nil && b[0] == 1
}

// Apply runs only from the staged copy. No destination or file list is
// accepted from the command line.
func Apply() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	l := packageLayout(runtime.GOOS, runtime.GOARCH)
	dir, err := l.directory(exe)
	if err != nil || filepath.Base(dir) != stageName {
		return errors.New("not running from an NXKit update folder")
	}
	s := Stage{dir, l}
	if _, err = os.Stdout.Write([]byte{1}); err != nil {
		return err
	}
	if !readSignal(os.Stdin) {
		if runtime.GOOS != "windows" {
			s.Discard()
		}
		return errors.New("update was not confirmed")
	}
	target := filepath.Join(filepath.Dir(dir), l.executable)
	err = s.install(func() error { return startAndWait(launchCommand(target, RestartFlag), 60*time.Second) })
	if err != nil {
		// The previous installation has been restored unless rollback itself
		// failed. Leave any unrestored backups in place for manual recovery.
		if _, backupErr := os.Stat(filepath.Join(dir, "old")); os.IsNotExist(backupErr) {
			if launchErr := launchCommand(target, FailedFlag).Start(); launchErr != nil {
				return errors.Join(err, launchErr)
			}
		}
	}
	return err
}

// Started acknowledges startup from the new application's GUI event loop.
func Started(updated bool) {
	if updated {
		os.Stdout.Write([]byte{1})
	}
	// Windows locks the helper EXE and DLLs until it exits. Remove only
	// those known files, and only after the helper has removed the backup.
	if runtime.GOOS == "windows" {
		go cleanupWindows()
	}
}

func cleanupWindows() {
	l := packageLayout("windows", "amd64")
	exe, err := os.Executable()
	if err != nil {
		return
	}
	dir, err := l.directory(exe)
	if err != nil {
		return
	}
	stage := filepath.Join(dir, stageName)
	for i := 0; i < 100; i++ {
		time.Sleep(100 * time.Millisecond)
		info, err := os.Lstat(stage)
		if err != nil || !info.IsDir() {
			return
		}
		if _, err = os.Lstat(filepath.Join(stage, "old")); !os.IsNotExist(err) {
			continue
		}
		if err = os.Remove(filepath.Join(stage, l.executable)); err == nil {
			for _, name := range l.files[1:] {
				os.Remove(filepath.Join(stage, name))
			}
			os.Remove(stage)
			return
		}
	}
}

func (s *Stage) install(launch func() error) error {
	dir := filepath.Dir(s.dir)
	backup := filepath.Join(s.dir, "old")
	if err := os.Mkdir(backup, 0700); err != nil {
		return err
	}
	var saved, installed []string
	apply := func() error {
		for _, name := range s.files {
			from, to := filepath.Join(s.dir, name), filepath.Join(dir, name)
			existing, err := os.Lstat(to)
			if err == nil {
				if (s.platform == "darwin" && !existing.IsDir()) || (s.platform != "darwin" && !existing.Mode().IsRegular()) {
					return fmt.Errorf("unexpected installation entry %s", name)
				}
				// Hard-link the Linux backup so replacement is one atomic rename.
				old := filepath.Join(backup, name)
				if s.platform == "linux" {
					err = os.Link(to, old)
				} else {
					err = moveAside(to, old)
				}
				if err != nil {
					return err
				}
				saved = append(saved, name)
			} else if !os.IsNotExist(err) || name == s.files[0] {
				return err
			}
			if s.platform == "windows" {
				// The staged process is using these DLLs and its own executable.
				// Copy them before renaming and leave obsolete optional DLLs behind.
				if _, err = os.Stat(from); os.IsNotExist(err) && name != s.executable && name != "libusb-1.0.dll" {
					continue
				}
				next := filepath.Join(s.dir, "next")
				data, err := os.ReadFile(from)
				if err != nil {
					return err
				}
				if err = os.WriteFile(next, data, 0755); err != nil {
					return err
				}
				from = next
			}
			if err = os.Rename(from, to); err != nil {
				return err
			}
			installed = append(installed, name)
		}
		return launch()
	}
	err := apply()
	if err != nil {
		var rollback error
		for _, name := range installed {
			rollback = errors.Join(rollback, os.Rename(filepath.Join(dir, name), filepath.Join(s.dir, "failed-"+name)))
		}
		for _, name := range saved {
			rollback = errors.Join(rollback, os.Rename(filepath.Join(backup, name), filepath.Join(dir, name)))
		}
		if rollback != nil {
			return errors.Join(err, fmt.Errorf("restore backup in %s: %w", backup, rollback))
		}
	}
	for _, name := range installed {
		os.RemoveAll(filepath.Join(s.dir, "failed-"+name))
	}
	os.Remove(filepath.Join(s.dir, "next"))
	os.RemoveAll(backup)
	if s.platform != "windows" {
		s.Discard()
	}
	return err
}

func moveAside(from, to string) error {
	// On Windows the previous process may still be releasing its image.
	err := os.Rename(from, to)
	for i := 0; runtime.GOOS == "windows" && err != nil && i < 50; i++ {
		time.Sleep(100 * time.Millisecond)
		err = os.Rename(from, to)
	}
	return err
}
