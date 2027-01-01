package switchlink

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const (
	CompanionFilename = "nxkit-companion.nro"
	maxCompanionSize  = 64 << 20
)

func (s *Session) CopyFile(path, folder string) error {
	return s.CopyFileAs(path, folder, filepath.Base(path))
}

// ReplaceFile sends a file and allows the companion to replace a file at the destination.
func (s *Session) ReplaceFile(path, folder string) error {
	return s.copyFile(path, folder, filepath.Base(path), "copy-replace")
}

func (s *Session) CopyFileAs(path, folder, name string) error {
	return s.copyFile(path, folder, name, "copy")
}

func (s *Session) copyFile(path, folder, name, action string) error {
	destination := sdCopyDestination(folder, name)
	if strings.Contains(name, "/") || !validSDPath(destination) {
		return errors.New("enter an SD folder with a valid path and choose a file with a valid filename")
	}
	pkg, err := openTransferParts(name, []string{path}, true)
	if err != nil {
		return err
	}
	return s.queue(pkg, action, destination)
}

func sdCopyDestination(folder, name string) string {
	folder = strings.Trim(strings.TrimPrefix(strings.TrimSpace(folder), "sdmc:"), "/")
	if folder != "" {
		return folder + "/" + name
	}
	return name
}

func (s *Session) UpdateCompanion(path string) error {
	name := filepath.Base(path)
	if !strings.EqualFold(filepath.Ext(name), ".nro") {
		return errors.New("choose a companion NRO")
	}
	pkg, err := openTransferParts(name, []string{path}, false)
	if err != nil {
		return err
	}
	return s.queueCompanionUpdate(pkg)
}

// UpdateCompanionData queues an update from an in-memory NRO.
func (s *Session) UpdateCompanionData(nro []byte) error {
	if len(nro) > maxCompanionSize {
		return errors.New("companion NRO exceeds 64 MiB")
	}
	return s.queueCompanionUpdate(&Package{
		Name: CompanionFilename,
		size: int64(len(nro)),
		data: bytes.NewReader(bytes.Clone(nro)),
	})
}

func (s *Session) queueCompanionUpdate(pkg *Package) error {
	if pkg.Size() > maxCompanionSize {
		pkg.Close()
		return errors.New("companion NRO exceeds 64 MiB")
	}
	var magic [4]byte
	if _, err := pkg.ReadAt(magic[:], 16); err != nil || string(magic[:]) != "NRO0" {
		pkg.Close()
		return errors.New("the companion file is not an NRO")
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, io.NewSectionReader(pkg, 0, pkg.Size())); err != nil {
		pkg.Close()
		return err
	}
	return s.queue(pkg, "update", hex.EncodeToString(hash.Sum(nil)))
}

func validSDPath(path string) bool {
	if len(path) == 0 || len(path) > 384 || !utf8.ValidString(path) {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if part == "" || len(part) > 255 || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") ||
			strings.ContainsAny(part, "\\:*?\"<>|") ||
			strings.ContainsFunc(part, func(c rune) bool { return c < ' ' || c == 0x7f }) {
			return false
		}
	}
	return true
}

func jobLabel(action string) string {
	switch action {
	case "copy", "copy-replace":
		return "File copy"
	case "copy-folder":
		return "Folder copy"
	case "sd-download":
		return "File download"
	case "sd-mkdir":
		return "Create folder"
	case "sd-rename":
		return "Rename"
	case "sd-move":
		return "Move"
	case "sd-delete":
		return "File deletion"
	case "update":
		return "Companion update"
	case "reset-version":
		return "Required version reset"
	case "rollback":
		return "Update removal"
	case "delete":
		return "Title deletion"
	case "save-export":
		return "Save export"
	case "save-restore":
		return "Save restore"
	default:
		return "Install"
	}
}
