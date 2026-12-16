package updater

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// Tagged macOS builds supply the final notarised ZIP. Only copies inside
// the test directory are unpacked, altered or replaced.
func TestSignedAppBundle(t *testing.T) {
	archivePath := os.Getenv("NXKIT_TEST_MAC_ZIP")
	if archivePath == "" {
		t.Skip("set NXKIT_TEST_MAC_ZIP to a Developer ID signed NXKit release ZIP")
	}
	dir := t.TempDir()
	must(t, exec.Command("/usr/bin/ditto", "-x", "-k", archivePath, dir).Run())
	l := packageLayout("darwin", runtime.GOARCH)
	f := newFeed(t, read(t, archivePath))
	r, err := check(t.Context(), f.base, f.key, "1.0.0", runtime.GOOS+"-"+runtime.GOARCH)
	must(t, err)
	s, err := r.prepare(t.Context(), filepath.Join(dir, l.executable), l)
	must(t, err)
	write(t, filepath.Join(s.dir, "NXKit.app/Contents/Resources/tampered"), []byte("unsealed"))
	if err = s.verifyMac(t.Context()); err == nil {
		t.Fatal("accepted altered app bundle")
	}
	s.Discard()
}
