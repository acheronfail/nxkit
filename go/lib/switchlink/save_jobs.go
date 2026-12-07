package switchlink

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
)

const saveUploadChunk = 512 << 10

func (j Job) statusReply(reportedState string) string {
	if j.Canceling {
		return "cancel"
	}
	if j.Action == "save-export" && reportedState == "complete" {
		switch j.State {
		case "failed":
			return "backup-failed"
		case "canceled":
			return "backup-canceled"
		}
	}
	return "continue"
}

type saveExport struct {
	file        *os.File
	destination string
	previous    os.FileInfo
	digest      hash.Hash
	size        uint64
}

func (s *Session) closeSaveExport() {
	if export := s.saveExport; export != nil {
		export.file.Close()
		os.Remove(export.file.Name())
		s.saveExport = nil
	}
}

func (s *Session) refreshSaves() {
	s.saves.Revision++
	s.saves.Pending = true
}

func (s *Session) RefreshSaves() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.connected() && s.device.SaveBackups {
		s.refreshSaves()
	}
}

func (s *Session) reportSaves(w http.ResponseWriter, r *http.Request) {
	revision, _ := strconv.ParseUint(r.PathValue("id"), 10, 64)
	inventory, err := decodeSaveInventory(http.MaxBytesReader(w, r.Body, maxCatalog))
	if err != nil {
		http.Error(w, "Invalid save inventory", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.device.SaveBackups && s.saves.Pending && revision == s.saves.Revision {
		inventory.Revision = revision
		s.saves = inventory
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Session) canUseSaves() error {
	if !s.connected() || s.job.Active() {
		return errors.New("connect a Switch and wait for the current operation to finish")
	}
	if !s.device.SaveBackups {
		return errors.New("update NXKit Companion to use save backups")
	}
	if s.saves.Pending || s.saves.Revision == 0 || s.saves.Error != "" {
		return errors.New("wait for the Switch to finish listing its saves")
	}
	return nil
}

func (s *Session) ExportSaves(path, title, profile string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.canUseSaves(); err != nil {
		return err
	}
	if !slices.ContainsFunc(s.saves.Entries, func(save SaveEntry) bool { return save.Matches(title, profile) }) {
		return errors.New("there are no saves matching this selection")
	}
	previous, err := os.Lstat(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if previous != nil && !previous.Mode().IsRegular() {
		return errors.New("choose a regular file as the backup destination")
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".nxkit-save-*.part")
	if err != nil {
		return err
	}
	s.saveExport = &saveExport{file: file, destination: path, previous: previous, digest: sha256.New()}
	s.job = Job{ID: s.job.ID + 1, Action: "save-export", Name: filepath.Base(path), Target: title + " " + profile, State: "queued"}
	s.note("Save export queued")
	return nil
}

func (s *Session) RestoreSaves(backup SaveBackup, profile string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.canUseSaves(); err != nil {
		return err
	}
	if backup.file == nil || len(backup.entries) == 0 {
		return errors.New("choose a verified NXKit save backup")
	}
	if err := s.saves.checkRestoreProfiles(backup.entries, profile); err != nil {
		return err
	}
	pkg, err := openTransferParts(filepath.Base(backup.path), []string{backup.path}, false)
	if err != nil {
		return err
	}
	info, err := pkg.parts[0].file.Stat()
	if err != nil || !os.SameFile(info, backup.file) || info.Size() != backup.file.Size() || !info.ModTime().Equal(backup.file.ModTime()) {
		pkg.Close()
		return errors.New("the backup changed after verification. Choose it again")
	}
	s.pkg = pkg
	s.job = Job{ID: s.job.ID + 1, Action: "save-restore", Name: pkg.Name, Target: profile, State: "queued", SourceSize: uint64(pkg.Size())}
	s.note("Save restore queued")
	return nil
}

// CheckRestoreProfiles verifies the proposed mapping against the connected console.
func (s SaveInventory) CheckRestoreProfiles(backup SaveBackup, profile string) error {
	return s.checkRestoreProfiles(backup.entries, profile)
}

func (s SaveInventory) checkRestoreProfiles(entries []SaveEntry, profile string) error {
	if len(entries) == 0 {
		return nil
	}
	known := func(id string) bool {
		return slices.ContainsFunc(s.Profiles, func(p SaveProfile) bool { return p.ID == id })
	}
	if profile != AllSaves && !known(profile) {
		return errors.New("choose a user on the connected Switch")
	}
	source := ""
	for _, entry := range entries {
		id := entry.ProfileID
		if id == SharedSaveProfile {
			continue
		}
		if profile == AllSaves {
			if !known(id) {
				return errors.New("this backup contains a user who is missing from the connected Switch")
			}
			continue
		}
		if source != "" && source != id {
			return errors.New("a backup for multiple users must be restored to its original users")
		}
		source = id
	}
	if profile != AllSaves && source == "" {
		return errors.New("this backup contains only shared saves")
	}
	return nil
}

func (s *Session) uploadSaveChunk(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseUint(r.PathValue("id"), 10, 64)
	offset, err := strconv.ParseUint(r.PathValue("offset"), 10, 64)
	if err != nil {
		http.Error(w, "Invalid backup offset", http.StatusBadRequest)
		return
	}
	chunk, err := io.ReadAll(http.MaxBytesReader(w, r.Body, saveUploadChunk))
	if err != nil || len(chunk) == 0 {
		http.Error(w, "Invalid backup chunk", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	export := s.saveExport
	if s.closed || id != s.job.ID || s.job.State != "running" || export == nil {
		http.NotFound(w, r)
		return
	}
	if s.job.Canceling {
		http.Error(w, "Export canceled", http.StatusConflict)
		return
	}
	if offset != export.size || export.size+uint64(len(chunk)) > 1<<50 {
		http.Error(w, "Unexpected backup offset or size", http.StatusConflict)
		return
	}
	if _, err := export.file.Write(chunk); err != nil {
		s.closeSaveExport()
		http.Error(w, "Could not write the backup on the computer", http.StatusInsufficientStorage)
		return
	}
	export.digest.Write(chunk)
	export.size += uint64(len(chunk))
	w.WriteHeader(http.StatusNoContent)
}

func (s *Session) publishSaveExport(size uint64, digest string) error {
	export := s.saveExport
	if export == nil || export.size != size || size == 0 || !sameSecret(hex.EncodeToString(export.digest.Sum(nil)), digest) {
		return errors.New("backup transfer could not be verified")
	}
	if err := export.file.Sync(); err != nil {
		return fmt.Errorf("flush backup: %w", err)
	}
	if err := export.file.Close(); err != nil {
		return fmt.Errorf("close backup: %w", err)
	}
	current, err := os.Lstat(export.destination)
	if export.previous == nil {
		if !errors.Is(err, os.ErrNotExist) {
			return errors.New("the destination changed during the export")
		}
	} else if err != nil || !os.SameFile(current, export.previous) || current.Size() != export.previous.Size() ||
		!current.ModTime().Equal(export.previous.ModTime()) {
		return errors.New("the destination changed during the export")
	}
	if err := os.Rename(export.file.Name(), export.destination); err != nil {
		return fmt.Errorf("save backup: %w", err)
	}
	s.saveExport = nil
	return nil
}
