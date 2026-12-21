package switchlink

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
)

func (j Job) statusReply(reportedState string) string {
	if j.Canceling {
		return "cancel"
	}
	if j.Action == "rollback" && j.State == "running" && j.Phase == "launch-warning" {
		if j.launchReply == "" {
			return "wait"
		}
		return j.launchReply
	}
	if j.Action == "install" && j.State == "running" && j.Phase == "firmware" {
		if j.PendingFirmware != "" {
			return "wait"
		}
		return "firmware-approved"
	}
	if reportedState == "complete" && (j.Action == "save-export" || j.Action == "sd-download") {
		prefix := "backup"
		if j.Action == "sd-download" {
			prefix = "download"
		}
		switch j.State {
		case "failed":
			return prefix + "-failed"
		case "canceled":
			return prefix + "-canceled"
		}
	}
	return "continue"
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
	if err := s.stageIncomingFile(path, ".nxkit-save-*.part"); err != nil {
		return err
	}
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
