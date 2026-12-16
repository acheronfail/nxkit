// Package updater checks signed NXKit releases and stages desktop updates.
package updater

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	Releases   = "https://github.com/acheronfail/nxkit/releases"
	maxArchive = 256 << 20
)

// PublicKey is set by the release build. Unconfigured builds cannot self-update.
var PublicKey string

var targets = map[string]string{
	"darwin-arm64":  "NXKit-%s-macos-arm64.zip",
	"darwin-amd64":  "NXKit-%s-macos-amd64.zip",
	"windows-amd64": "nxkit-%s-windows-amd64.zip",
	"linux-amd64":   "nxkit-%s-linux-amd64.zip",
}
var versionPattern = regexp.MustCompile(`^(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$`)

func Stable(version string) bool { return versionPattern.MatchString(version) && version != "0.0.0" }

func newer(version, current string) bool {
	a, b := strings.Split(version, "."), strings.Split(current, ".")
	for i := range a {
		x, _ := strconv.Atoi(a[i])
		y, _ := strconv.Atoi(b[i])
		if x != y {
			return x > y
		}
	}
	return false
}

type artifact struct {
	File   string `json:"file"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

type manifest struct {
	Version   string              `json:"version"`
	Platforms map[string]artifact `json:"platforms"`
}

func decodeKey(key string) (ed25519.PublicKey, error) {
	b, err := base64.StdEncoding.DecodeString(key)
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, errors.New("missing or invalid NXKit update public key")
	}
	return b, nil
}

// SignRelease hashes only the final, packaged release archives.
func SignRelease(dir, version, publicKey, seed string) error {
	if !Stable(version) {
		return errors.New("expected a stable release version")
	}
	pub, err := decodeKey(publicKey)
	if err != nil {
		return err
	}
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(seed))
	if err != nil || len(b) != ed25519.SeedSize {
		return errors.New("missing or invalid update signing seed")
	}
	key := ed25519.NewKeyFromSeed(b)
	if !pub.Equal(key.Public()) {
		return errors.New("update signing key does not match the embedded public key")
	}
	m := manifest{version, make(map[string]artifact)}
	for target, pattern := range targets {
		name := fmt.Sprintf(pattern, version)
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		h := sha256.New()
		n, err := io.Copy(h, io.LimitReader(f, maxArchive+1))
		f.Close()
		if err != nil {
			return err
		}
		if n == 0 || n > maxArchive {
			return fmt.Errorf("invalid release size for %s", name)
		}
		m.Platforms[target] = artifact{name, hex.EncodeToString(h.Sum(nil)), n}
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(dir, "update.json"), data, 0644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "update.json.sig"), ed25519.Sign(key, data), 0644)
}

type Release struct {
	Version string
	asset   artifact
	base    string
}

func (r Release) Notes() string       { return r.base + "/tag/v" + r.Version }
func (r Release) DownloadURL() string { return r.base + "/download/v" + r.Version + "/" + r.asset.File }

func Check(ctx context.Context, current string) (*Release, error) {
	return check(ctx, Releases, PublicKey, current, runtime.GOOS+"-"+runtime.GOARCH)
}

func check(ctx context.Context, base, key, current, target string) (*Release, error) {
	pub, err := decodeKey(key)
	if err != nil {
		return nil, err
	}
	if !Stable(current) {
		return nil, errors.New("expected a stable installed version")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	url := base + "/latest/download/update.json"
	var data, sig strings.Builder
	if err = fetch(ctx, url, &data, 64<<10); err != nil {
		return nil, err
	}
	if err = fetch(ctx, url+".sig", &sig, ed25519.SignatureSize); err != nil {
		return nil, err
	}
	raw := []byte(data.String())
	if !ed25519.Verify(pub, raw, []byte(sig.String())) {
		return nil, errors.New("invalid NXKit release signature")
	}
	var m manifest
	if err = json.Unmarshal(raw, &m); err != nil || !Stable(m.Version) {
		return nil, errors.New("invalid NXKit release manifest")
	}
	if !newer(m.Version, current) {
		return nil, nil
	}
	pattern, ok := targets[target]
	if !ok {
		return nil, fmt.Errorf("unsupported NXKit target %s", target)
	}
	a := m.Platforms[target]
	digest, err := hex.DecodeString(a.SHA256)
	if a.File != fmt.Sprintf(pattern, m.Version) || err != nil || len(digest) != sha256.Size || a.Size <= 0 || a.Size > maxArchive {
		return nil, fmt.Errorf("invalid or missing release for %s", target)
	}
	return &Release{m.Version, a, base}, nil
}

func fetch(ctx context.Context, url string, w io.Writer, limit int64) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("update request failed (%s)", resp.Status)
	}
	if resp.ContentLength > limit {
		return errors.New("update response too large")
	}
	n, err := io.Copy(w, io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return err
	}
	if n > limit {
		return errors.New("update response too large")
	}
	return nil
}
