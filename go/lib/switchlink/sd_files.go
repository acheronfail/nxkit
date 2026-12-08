package switchlink

import (
	"errors"
	"slices"
)

// selectedSDFile resolves a name from a current listing. Call with the session locked.
func (s *Session) selectedSDFile(revision uint64, name string) (string, error) {
	if !s.connected() || s.job.Active() {
		return "", errors.New("connect a Switch and wait for the current operation to finish")
	}
	if !s.device.SDFiles {
		return "", errors.New("update NXKit Companion to download or delete SD files")
	}
	listing := s.folders
	if revision == 0 || listing.Revision != revision || listing.Pending || listing.Error != "" {
		return "", errors.New("refresh the SD folder and select the file again")
	}
	if !slices.Contains(listing.Entries, SDEntry{Name: name}) {
		return "", errors.New("select a file on the SD card")
	}
	destination := name
	if listing.Path != "" {
		destination = listing.Path + "/" + name
	}
	return destination, nil
}

func (s *Session) DownloadSDFile(revision uint64, name, destination string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	path, err := s.selectedSDFile(revision, name)
	if err != nil {
		return err
	}
	if err := s.stageIncomingFile(destination, ".nxkit-download-*.part"); err != nil {
		return err
	}
	s.job = Job{ID: s.job.ID + 1, Action: "sd-download", Name: name, Target: path, State: "queued"}
	s.note("File download queued")
	return nil
}

func (s *Session) DeleteSDFile(revision uint64, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	path, err := s.selectedSDFile(revision, name)
	if err != nil {
		return err
	}
	s.job = Job{ID: s.job.ID + 1, Action: "sd-delete", Name: name, Target: path, State: "queued"}
	s.note("File deletion queued")
	return nil
}
