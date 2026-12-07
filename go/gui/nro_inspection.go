package gui

import (
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"os"
	"strings"

	"github.com/acheronfail/nxkit/lib/nacp"
	"github.com/acheronfail/nxkit/lib/romfs"
)

type nroInspection struct {
	path    string
	file    os.FileInfo
	title   string
	author  string
	version string
	icon    image.Image
	romSize int64
	notices []string
}

const maxNROIconPreviewBytes = 8 << 20

func inspectNRO(path string) (nroInspection, error) {
	if _, err := toolInputPath(path, false); err != nil {
		return nroInspection{}, err
	}
	input, err := os.Open(path)
	if err != nil {
		return nroInspection{}, err
	}
	defer input.Close()
	file, err := input.Stat()
	if err != nil {
		return nroInspection{}, err
	}
	if !file.Mode().IsRegular() {
		return nroInspection{}, fmt.Errorf("choose a regular NRO file")
	}
	assets, err := readNROAssets(input, file.Size())
	if err != nil {
		return nroInspection{}, err
	}
	info := nroInspection{path: path, file: file}
	if assets.nacp != nil {
		var raw [0x4000]byte
		if _, err := io.ReadFull(assets.nacp, raw[:]); err != nil {
			info.notices = append(info.notices, "The app metadata is incomplete.")
		} else {
			metadata := nacp.NewNacp(raw[:])
			title, author := metadata.FirstTitleAndAuthor()
			info.title = strings.TrimSpace(strings.ToValidUTF8(title, "�"))
			info.author = strings.TrimSpace(strings.ToValidUTF8(author, "�"))
			info.version = strings.TrimSpace(strings.ToValidUTF8(metadata.GetVersion(), "�"))
		}
	}
	if assets.icon != nil {
		if assets.icon.Size() <= maxNROIconPreviewBytes {
			cfg, err := jpeg.DecodeConfig(assets.icon)
			if err == nil && cfg.Width > 0 && cfg.Width <= 2048 && cfg.Height > 0 && cfg.Height <= 2048 {
				_, _ = assets.icon.Seek(0, io.SeekStart)
				info.icon, _ = jpeg.Decode(assets.icon)
			}
		}
		if info.icon == nil {
			info.notices = append(info.notices, "The embedded icon couldn’t be previewed.")
		}
	}
	if assets.romfs != nil {
		info.romSize = assets.romfs.Size()
	}
	return info, nil
}

func (info nroInspection) openRomFS() (*os.File, *romfs.RomFs, error) {
	if _, err := toolInputPath(info.path, false); err != nil {
		return nil, nil, err
	}
	input, err := os.Open(info.path)
	if err != nil {
		return nil, nil, err
	}
	fs, err := info.readRomFS(input)
	if err != nil {
		_ = input.Close()
		return nil, nil, err
	}
	return input, fs, nil
}

func (info nroInspection) readRomFS(input *os.File) (*romfs.RomFs, error) {
	file, err := input.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(info.file, file) || file.Size() != info.file.Size() || !file.ModTime().Equal(info.file.ModTime()) {
		return nil, fmt.Errorf("the NRO changed. Choose it again to inspect the updated file")
	}
	assets, err := readNROAssets(input, file.Size())
	if err != nil {
		return nil, err
	}
	if assets.romfs == nil {
		return nil, fmt.Errorf("this NRO has no embedded RomFS")
	}
	return romfs.NewRomFs(assets.romfs)
}

func (info nroInspection) saveRomFSFile(source, destination string) error {
	input, fs, err := info.openRomFS()
	if err != nil {
		return err
	}
	defer input.Close()
	entry, err := fs.OpenFile(source)
	if err != nil {
		return err
	}
	out, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0666)
	if err != nil {
		return err
	}
	n, copyErr := io.Copy(out, entry)
	if copyErr == nil && n != entry.Size() {
		copyErr = io.ErrUnexpectedEOF
	}
	if err := errors.Join(copyErr, out.Close()); err != nil {
		return errors.Join(err, os.Remove(destination))
	}
	return nil
}
