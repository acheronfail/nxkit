package updater

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func write(t *testing.T, name string, data []byte) {
	t.Helper()
	must(t, os.MkdirAll(filepath.Dir(name), 0755))
	must(t, os.WriteFile(name, data, 0755))
}
func read(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	must(t, err)
	return b
}
func absent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("expected %s absent, got %v", path, err)
	}
}

func archive(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for name, data := range files {
		f, err := z.Create(name)
		must(t, err)
		_, err = f.Write(data)
		must(t, err)
	}
	must(t, z.Close())
	return buf.Bytes()
}

const version = "1.10.2"

type feed struct {
	dir, base, key, seed string
	signing              ed25519.PrivateKey
}

func newFeed(t *testing.T, data []byte) feed {
	t.Helper()
	dir := t.TempDir()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	must(t, err)
	for _, pattern := range targets {
		write(t, filepath.Join(dir, fmt.Sprintf(pattern, version)), data)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch filepath.ToSlash(filepath.Dir(r.URL.Path)) {
		case "/latest/download", "/download/v" + version:
			http.ServeFile(w, r, filepath.Join(dir, filepath.Base(r.URL.Path)))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	f := feed{dir, server.URL, base64.StdEncoding.EncodeToString(pub), base64.StdEncoding.EncodeToString(key.Seed()), key}
	must(t, SignRelease(dir, version, f.key, f.seed))
	return f
}

func TestRelease(t *testing.T) {
	f := newFeed(t, []byte("original"))
	for target, pattern := range targets {
		r, err := check(t.Context(), f.base, f.key, "1.9.88", target)
		must(t, err)
		if r == nil || r.Version != version || r.DownloadURL() != f.base+"/download/v"+version+"/"+fmt.Sprintf(pattern, version) || r.Notes() != f.base+"/tag/v"+version {
			t.Fatalf("wrong asset for %s: %#v", target, r)
		}
	}
	for _, v := range []string{"1.10.2", "1.10.3", "2.0.0", "1.100.0"} {
		r, err := check(t.Context(), f.base, f.key, v, "darwin-arm64")
		must(t, err)
		if r != nil {
			t.Fatalf("offered downgrade from %s", v)
		}
	}
	for _, v := range []string{"0.0.0", "1.2.3-dev-abcdef", "v1.2.3", "1.02.3", "1.2", "1.0.0\n", "../bad", "1.0.0+test"} {
		if Stable(v) {
			t.Errorf("accepted invalid release %q", v)
		}
		if err := SignRelease(f.dir, v, f.key, f.seed); err == nil {
			t.Errorf("signed %q", v)
		}
	}
	if err := SignRelease(f.dir, version, f.key, base64.StdEncoding.EncodeToString(make([]byte, 32))); err == nil {
		t.Fatal("accepted mismatched public key")
	}
	if err := SignRelease(f.dir, version, f.key, ""); err == nil {
		t.Fatal("accepted empty secret")
	}
	must(t, os.Remove(filepath.Join(f.dir, fmt.Sprintf(targets["windows-amd64"], version))))
	if err := SignRelease(f.dir, version, f.key, f.seed); err == nil {
		t.Fatal("signed incomplete release")
	}
}

func TestRejectInvalidFeed(t *testing.T) {
	f := newFeed(t, []byte("original"))
	path := filepath.Join(f.dir, "update.json")
	original := read(t, path)
	reject := func(label, key, target string) {
		t.Helper()
		if r, err := check(t.Context(), f.base, key, "1.0.0", target); err == nil || r != nil {
			t.Fatalf("accepted %s", label)
		}
	}
	const target = "linux-amd64"
	reject("unknown platform", f.key, "linux-386")
	reject("no key", "", target)
	reject("wrong key", base64.StdEncoding.EncodeToString(make([]byte, 32)), target)
	write(t, path, append(original, ' '))
	reject("changed manifest", f.key, target)
	for label, change := range map[string]func(*manifest, *artifact){
		"traversal":          func(_ *manifest, a *artifact) { a.File = "../NXKit" },
		"wrong architecture": func(_ *manifest, a *artifact) { a.File = fmt.Sprintf(targets["darwin-arm64"], version) },
		"invalid digest":     func(_ *manifest, a *artifact) { a.SHA256 = strings.Repeat("z", 64) },
		"zero size":          func(_ *manifest, a *artifact) { a.Size = 0 },
		"too large":          func(_ *manifest, a *artifact) { a.Size = maxArchive + 1 },
		"prerelease":         func(m *manifest, _ *artifact) { m.Version = "1.11.0-beta" },
	} {
		var m manifest
		must(t, json.Unmarshal(original, &m))
		a := m.Platforms[target]
		change(&m, &a)
		m.Platforms[target] = a
		data, err := json.Marshal(m)
		must(t, err)
		write(t, path, data)
		write(t, path+".sig", ed25519.Sign(f.signing, data))
		reject(label, f.key, target)
	}
	write(t, path, make([]byte, 65537))
	reject("oversized manifest", f.key, target)
	write(t, path, original)
	write(t, path+".sig", make([]byte, 65))
	reject("oversized signature", f.key, target)
	must(t, os.Remove(path+".sig"))
	reject("missing signature", f.key, target)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := check(ctx, f.base, f.key, "1.0.0", target); err == nil {
		t.Fatal("ignored cancellation")
	}
}

func TestPrepare(t *testing.T) {
	l := packageLayout("linux", "amd64")
	dir := t.TempDir()
	exe := filepath.Join(dir, l.executable)
	write(t, exe, []byte("old"))
	files := map[string][]byte{"NXKit.desktop": nil, "nxkit-icon-subtle.png": nil}
	if runtime.GOOS == "windows" {
		l = packageLayout("windows", "amd64")
		files = map[string][]byte{"libusb-1.0.dll": {1}}
		exe = filepath.Join(dir, l.executable)
		write(t, exe, []byte("old"))
	}
	files[l.executable] = []byte("new")
	data := archive(t, files)
	f := newFeed(t, data)
	r, err := check(t.Context(), f.base, f.key, "1.0.0", l.platform+"-amd64")
	must(t, err)
	s, err := r.prepare(t.Context(), exe, l)
	must(t, err)
	if _, err = r.prepare(t.Context(), exe, l); err == nil {
		t.Fatal("concurrent staging succeeded")
	}
	if got := string(read(t, filepath.Join(s.dir, l.executable))); got != "new" {
		t.Fatal(got)
	}
	absent(t, filepath.Join(s.dir, "update.zip"))
	absent(t, filepath.Join(s.dir, "NXKit.desktop"))
	s.Discard()
	for _, bad := range [][]byte{data[:len(data)-1], append(data, 1), bytes.Repeat([]byte("x"), len(data))} {
		write(t, filepath.Join(f.dir, r.asset.File), bad)
		if _, err = r.prepare(t.Context(), exe, l); err == nil {
			t.Fatal("accepted corrupt ZIP")
		}
		absent(t, s.dir)
	}
	if string(read(t, exe)) != "old" {
		t.Fatal("overwrote original")
	}
	if _, err = r.prepare(t.Context(), exe+".renamed", l); err == nil {
		t.Fatal("updated unexpected executable")
	}
}

func TestUnsafeArchive(t *testing.T) {
	l := packageLayout("windows", "amd64")
	for _, name := range []string{"../escape", "/abs", "C:/abs", "sub/../bad", `..\test`, "other.exe", "libusb-1.0.dll:stream", "LIBUSB-1.0.DLL"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			s := Stage{filepath.Join(dir, stageName), l}
			must(t, os.Mkdir(s.dir, 0700))
			path := filepath.Join(dir, "test.zip")
			write(t, path, archive(t, map[string][]byte{l.executable: {1}, "libusb-1.0.dll": {1}, name: {1}}))
			if err := s.unpack(t.Context(), path); err == nil {
				t.Fatal("accepted unsafe path")
			}
			absent(t, filepath.Join(dir, "escape"))
		})
	}
	for _, files := range []map[string][]byte{{l.executable: {1}}, {"libusb-1.0.dll": {1}}, {"libusb-1.0.dll": {1}, l.executable: nil}} {
		s := Stage{t.TempDir(), l}
		path := filepath.Join(s.dir, "test.zip")
		write(t, path, archive(t, files))
		if err := s.unpack(t.Context(), path); err == nil {
			t.Fatal("accepted missing or empty component")
		}
	}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	h := &zip.FileHeader{Name: l.executable}
	h.SetMode(os.ModeSymlink | 0777)
	_, err := z.CreateHeader(h)
	must(t, err)
	must(t, z.Close())
	s := Stage{t.TempDir(), l}
	path := filepath.Join(s.dir, "test.zip")
	write(t, path, buf.Bytes())
	if err := s.unpack(t.Context(), path); err == nil || !strings.Contains(err.Error(), "invalid update entry") {
		t.Fatalf("symlink: %v", err)
	}
}
