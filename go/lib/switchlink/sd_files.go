package switchlink

import (
	"errors"
	"path"
	"slices"
	"strings"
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
	if !slices.ContainsFunc(listing.Entries, func(e SDEntry) bool { return e.Name == name && !e.IsFolder }) {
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

func (j Job) sdEdit() bool {
	return j.Action == "sd-mkdir" || j.Action == "sd-rename" || j.Action == "sd-move"
}

func (s *Session) CreateSDFolder(rev uint64, name string) error {
	return s.editSD(rev, "sd-mkdir", "", name, "")
}
func (s *Session) RenameSDEntry(rev uint64, name, newName string) error {
	return s.editSD(rev, "sd-rename", name, newName, "")
}
func (s *Session) MoveSDEntry(rev uint64, name, directory string) error {
	return s.editSD(rev, "sd-move", name, name, directory)
}

func (s *Session) editSD(rev uint64, action, name, leaf, dir string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.folders
	if !s.connected() || !s.device.SDManage || s.job.Active() || rev == 0 || f.Revision != rev || f.Pending || f.Error != "" {
		return errors.New("refresh the folder on a connected, idle Switch with an updated Companion")
	}
	if action != "sd-move" {
		dir = f.Path
	}
	if !ValidSDFolder(dir) || !validSDPath(leaf) || strings.Contains(leaf, "/") {
		return errors.New("enter a valid SD folder and item name")
	}
	target := path.Join(dir, leaf)
	if !validSDPath(target) {
		return errors.New("the destination path is too long")
	}
	var source string
	if action != "sd-mkdir" {
		i := slices.IndexFunc(f.Entries, func(e SDEntry) bool { return e.Name == name })
		if i < 0 {
			return errors.New("select an existing item")
		}
		source = path.Join(f.Path, name)
		if f.Entries[i].IsFolder && strings.HasPrefix(strings.ToLower(dir)+"/", strings.ToLower(source)+"/") {
			return errors.New("cannot move a folder inside itself")
		}
	}
	if strings.EqualFold(dir, f.Path) && slices.ContainsFunc(f.Entries, func(e SDEntry) bool { return strings.EqualFold(e.Name, leaf) }) {
		return errors.New("an item with this name already exists")
	}
	s.job = Job{ID: s.job.ID + 1, Action: action, Name: leaf, Target: target, sdSource: source, State: "queued"}
	s.note(jobLabel(action) + " queued")
	return nil
}
