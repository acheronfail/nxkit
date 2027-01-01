package gui

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type payloadSource struct {
	name, description, repo, asset string
}

var payloadSources = []payloadSource{
	{"Hekate", "Boot manager and SD card tools", "CTCaer/hekate", "hekate_ctcaer_VERSION.bin"},
	{"Fusee", "Boot the matching Atmosphère version", "Atmosphere-NX/Atmosphere", "fusee.bin"},
	{"TegraExplorer", "Browse files and run scripts", "suchmememanyskill/TegraExplorer", "TegraExplorer.bin"},
}

type payloadRelease struct {
	version, filename, url, digest string
	size                           int64
}

var payloadVersion = regexp.MustCompile(`^v?([0-9]+\.)+[0-9]+$`)

func (s payloadSource) localName(version string) string {
	if strings.Contains(s.asset, "VERSION") {
		return strings.Replace(s.asset, "VERSION", version, 1)
	}
	return strings.TrimSuffix(s.asset, ".bin") + "_" + version + ".bin"
}

func fetchPayloadData(ctx context.Context, client *http.Client, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub returned %s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || int64(len(data)) > limit {
		return nil, errors.New("unexpected response size")
	}
	return data, nil
}

func (s payloadSource) latest(ctx context.Context, client *http.Client) (payloadRelease, error) {
	data, err := fetchPayloadData(ctx, client, "https://api.github.com/repos/"+s.repo+"/releases/latest", 2<<20)
	if err != nil {
		return payloadRelease{}, err
	}
	var release struct {
		Tag    string `json:"tag_name"`
		Assets []struct {
			Name, Digest string
			Size         int64
		}
	}
	if err := json.Unmarshal(data, &release); err != nil {
		return payloadRelease{}, err
	}
	if !payloadVersion.MatchString(release.Tag) {
		return payloadRelease{}, errors.New("unrecognized release version")
	}
	version := strings.TrimPrefix(release.Tag, "v")
	name := strings.Replace(s.asset, "VERSION", version, 1)
	for _, asset := range release.Assets {
		if asset.Name != name {
			continue
		}
		if asset.Size <= 0 || asset.Size > 4<<20 {
			return payloadRelease{}, errors.New("unexpected payload size")
		}
		return payloadRelease{
			version: version, filename: s.localName(version), size: asset.Size, digest: asset.Digest,
			url: "https://github.com/" + s.repo + "/releases/download/" + release.Tag + "/" + name,
		}, nil
	}
	return payloadRelease{}, fmt.Errorf("%s missing from release", name)
}

func (r payloadRelease) download(ctx context.Context, client *http.Client, directory string) error {
	target := filepath.Join(directory, r.filename)
	if _, err := os.Lstat(target); err == nil {
		// Never replace an existing local file, even on the first version check.
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	data, err := fetchPayloadData(ctx, client, r.url, r.size)
	if err != nil {
		return err
	}
	if int64(len(data)) != r.size {
		return errors.New("incomplete download")
	}
	if r.digest != "" && r.digest != fmt.Sprintf("sha256:%x", sha256.Sum256(data)) {
		return errors.New("payload checksum mismatch")
	}
	file, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		_ = os.Remove(target)
		return err
	}
	return nil
}
