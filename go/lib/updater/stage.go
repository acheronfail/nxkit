package updater

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const stageName = ".nxkit-update"

type layout struct {
	platform   string
	executable string   // path within the installation
	files      []string // top-level entries owned by NXKit
}

func packageLayout(platform, arch string) layout {
	switch platform {
	case "darwin":
		return layout{platform, filepath.Join("NXKit.app", "Contents", "MacOS", "nxkit-macos-"+arch), []string{"NXKit.app"}}
	case "windows":
		return layout{platform, "nxkit-windows-amd64.exe", []string{"nxkit-windows-amd64.exe", "libusb-1.0.dll", "libwinpthread-1.dll", "libgcc_s_seh-1.dll"}}
	default:
		return layout{platform, "nxkit-linux-amd64", []string{"nxkit-linux-amd64"}}
	}
}

func (l layout) directory(exe string) (string, error) {
	dir := exe
	for range strings.Split(l.executable, string(filepath.Separator)) {
		dir = filepath.Dir(dir)
	}
	if !filepath.IsAbs(exe) || filepath.Join(dir, l.executable) != exe || strings.Contains(dir, "/AppTranslocation/") {
		return "", errors.New("move NXKit into a writable folder using its original release name before updating")
	}
	return dir, nil
}

type Stage struct {
	dir string
	layout
}

// Discard removes a private stage before handing it to the installer.
func (s *Stage) Discard() { os.RemoveAll(s.dir) }

func (r Release) Prepare(ctx context.Context) (*Stage, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return r.prepare(ctx, exe, packageLayout(runtime.GOOS, runtime.GOARCH))
}

func (r Release) prepare(ctx context.Context, exe string, l layout) (*Stage, error) {
	dir, err := l.directory(exe)
	if err != nil {
		return nil, err
	}
	s := &Stage{filepath.Join(dir, stageName), l}
	// Exclusive creation prevents concurrent installs and protects any backup
	// left by a previous interrupted installation.
	if err = os.Mkdir(s.dir, 0700); err != nil {
		return nil, fmt.Errorf("cannot create update folder: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	if err = s.download(ctx, r); err != nil {
		s.Discard()
		return nil, err
	}
	return s, nil
}

func (s *Stage) download(ctx context.Context, r Release) error {
	archive := filepath.Join(s.dir, "update.zip")
	f, err := os.OpenFile(archive, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	h := sha256.New()
	err = fetch(ctx, r.DownloadURL(), io.MultiWriter(f, h), r.asset.Size)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	info, err := os.Stat(archive)
	if err != nil {
		return err
	}
	if info.Size() != r.asset.Size || hex.EncodeToString(h.Sum(nil)) != r.asset.SHA256 {
		return errors.New("NXKit download failed integrity verification")
	}
	if err = s.unpack(ctx, archive); err != nil {
		return err
	}
	return os.Remove(archive)
}

func (s *Stage) unpack(ctx context.Context, archive string) error {
	z, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer z.Close()
	if len(z.File) > 2048 {
		return errors.New("too many files in update")
	}
	var total uint64
	seen := map[string]bool{}
	for _, f := range z.File {
		name := strings.TrimSuffix(f.Name, "/")
		if !filepath.IsLocal(name) || strings.ContainsAny(name, `\:`) || filepath.ToSlash(filepath.Clean(name)) != name ||
			(!f.Mode().IsRegular() && !f.FileInfo().IsDir()) || f.UncompressedSize64 > 512<<20 || seen[strings.ToLower(name)] {
			return fmt.Errorf("invalid update entry %q", name)
		}
		seen[strings.ToLower(name)] = true
		total += f.UncompressedSize64
		if total > 512<<20 {
			return errors.New("unpacked update too large")
		}
		if s.platform == "darwin" {
			if name != "NXKit.app" && !strings.HasPrefix(name, "NXKit.app/") && name != "__MACOSX" && !strings.HasPrefix(name, "__MACOSX/") {
				return fmt.Errorf("unexpected bundle file %q", name)
			}
			continue
		}
		if s.platform == "linux" && (name == "NXKit.desktop" || name == "nxkit-icon-subtle.png") {
			continue
		}
		allowed := false
		for _, file := range s.files {
			if name == file {
				allowed = true
			}
		}
		if !allowed || !f.Mode().IsRegular() || f.UncompressedSize64 == 0 {
			return fmt.Errorf("unexpected update file %q", name)
		}
		if err = extractFile(f, filepath.Join(s.dir, name)); err != nil {
			return err
		}
	}
	if s.platform == "darwin" {
		// Preserve notarisation metadata and resource forks from the release ZIP.
		if err = exec.CommandContext(ctx, "/usr/bin/ditto", "-x", "-k", archive, s.dir).Run(); err != nil {
			return fmt.Errorf("extract app bundle: %w", err)
		}
		if err = s.verifyMac(ctx); err != nil {
			return err
		}
	}
	for _, name := range []string{s.executable, "libusb-1.0.dll"} {
		if name == "libusb-1.0.dll" && s.platform != "windows" {
			continue
		}
		info, err := os.Lstat(filepath.Join(s.dir, name))
		if err != nil || !info.Mode().IsRegular() || (s.platform != "windows" && info.Mode()&0111 == 0) {
			return fmt.Errorf("missing or invalid %s", name)
		}
	}
	return ctx.Err()
}

func extractFile(f *zip.File, path string) error {
	src, err := f.Open()
	if err != nil {
		return err
	}
	defer src.Close()
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0755)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, src)
	closeErr := out.Close()
	if err != nil {
		return err
	}
	return closeErr
}

func (s *Stage) verifyMac(ctx context.Context) error {
	current := filepath.Join(filepath.Dir(s.dir), "NXKit.app")
	details, err := exec.CommandContext(ctx, "/usr/bin/codesign", "-dv", "--verbose=4", current).CombinedOutput()
	if err != nil {
		return fmt.Errorf("read current app signature: %w", err)
	}
	team := teamPattern.FindSubmatch(details)
	if team == nil {
		return errors.New("current app is not signed by an Apple developer team")
	}
	requirement := `=anchor apple generic and identifier "fail.acheron.nxkit" and certificate leaf[subject.OU] = "` + string(team[1]) + `"`
	if err = exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "--deep", "--strict", "-R", requirement, filepath.Join(s.dir, "NXKit.app")).Run(); err != nil {
		return fmt.Errorf("invalid replacement app signature or developer identity: %w", err)
	}
	return nil
}

var teamPattern = regexp.MustCompile(`(?m)^TeamIdentifier=([A-Z0-9]{10})$`)
