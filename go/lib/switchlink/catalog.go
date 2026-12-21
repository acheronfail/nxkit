package switchlink

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

type Title struct {
	ID       string
	Name     string
	Version  string
	Contents []Content
}

type Content struct {
	ID      string
	Version uint32
	Kind    string
	Storage string
}

func decodeCatalog(r io.Reader) ([]Title, error) {
	var titles []Title
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 1024), 2048)
	for scanner.Scan() {
		fields := strings.Split(strings.ToValidUTF8(scanner.Text(), "�"), "\t")
		switch fields[0] {
		case "title":
			if len(fields) != 4 || !validTitleID(fields[1]) || len(titles) >= 32768 {
				return nil, fmt.Errorf("invalid title record")
			}
			titles = append(titles, Title{ID: fields[1], Name: fields[2], Version: fields[3]})
		case "content":
			if len(fields) != 5 || !validTitleID(fields[1]) || len(titles) == 0 {
				return nil, fmt.Errorf("invalid title content record")
			}
			version, err := strconv.ParseUint(fields[2], 10, 32)
			if err != nil {
				return nil, err
			}
			title := &titles[len(titles)-1]
			title.Contents = append(title.Contents, Content{ID: fields[1], Version: uint32(version), Kind: fields[3], Storage: fields[4]})
		default:
			return nil, fmt.Errorf("unknown title record")
		}
	}
	return titles, scanner.Err()
}

func validTitleID(value string) bool {
	if len(value) != 16 {
		return false
	}
	_, err := strconv.ParseUint(value, 16, 64)
	return err == nil
}

// DeleteTitle queues removal of the entire installed application from the catalog shown to the user.
func (s *Session) DeleteTitle(revision uint64, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.connected() || s.job.Active() {
		return errors.New("connect a Switch and wait for the current operation to finish")
	}
	if !s.device.Deletion {
		return errors.New("update NXKit Companion to delete titles")
	}
	if revision != s.catalogResult || revision != s.catalogRequest {
		return errors.New("the installed title list changed. Select the title and try again")
	}
	for _, title := range s.titles {
		if title.ID == id && len(title.Contents) != 0 {
			name := title.Name
			if name == "" {
				name = title.ID
			}
			s.job = Job{ID: s.job.ID + 1, Action: "delete", Name: name, Target: id, State: "queued"}
			s.note("Title deletion queued for " + id)
			return nil
		}
	}
	return errors.New("the title is no longer installed")
}

// UpdateRollback identifies one installed patch and the highest remaining
// patch (or the base game). Never guess between duplicate storage records.
type UpdateRollback struct {
	Remove, Keep Content
}

func (t Title) RollbackPlan() (UpdateRollback, bool) {
	plan, ok := t.versions()
	return plan, ok && plan.Remove.ID != ""
}

// InstalledVersion excludes DLC, which has an independent version number.
func (t Title) InstalledVersion() (Content, bool) {
	plan, ok := t.versions()
	if plan.Remove.ID != "" {
		return plan.Remove, ok
	}
	return plan.Keep, ok
}

func (t Title) versions() (UpdateRollback, bool) {
	var plan UpdateRollback
	app, err := strconv.ParseUint(t.ID, 16, 64)
	if err != nil || app>>48 != 0x0100 || app&0xfff != 0 {
		return plan, false
	}
	var base Content
	seen := make(map[uint32]bool)
	for _, c := range t.Contents {
		if c.Kind != "Update" && c.Kind != "Base" {
			continue
		}
		if c.Storage != "SD card" && c.Storage != "Internal" {
			return plan, false
		}
		if c.Kind == "Base" {
			if c.ID != t.ID || base.ID != "" {
				return plan, false
			}
			base = c
			continue
		}
		if c.ID != fmt.Sprintf("%016x", app|0x800) || c.Version == 0 || seen[c.Version] {
			return plan, false
		}
		seen[c.Version] = true
		if c.Version > plan.Remove.Version {
			plan.Keep, plan.Remove = plan.Remove, c
		} else if c.Version > plan.Keep.Version {
			plan.Keep = c
		}
	}
	if plan.Keep.ID == "" {
		plan.Keep = base
	}
	return plan, base.ID != "" && (plan.Remove.ID == "" || plan.Remove.Version > plan.Keep.Version) && plan.Keep.Version >= base.Version
}

func (s *Session) RollbackUpdate(revision uint64, id string, expected UpdateRollback) error {
	return s.queueVersionChange(revision, id, "rollback", expected)
}

func (s *Session) ResetRequiredVersion(revision uint64, id string, expected Content) error {
	return s.queueVersionChange(revision, id, "reset-version", UpdateRollback{Keep: expected})
}

func (s *Session) queueVersionChange(revision uint64, id, action string, expected UpdateRollback) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || !s.connected() || s.job.Active() {
		return errors.New("connect a Switch and wait for the current operation to finish")
	}
	if action == "rollback" && !s.device.Rollback || action == "reset-version" && !s.device.LaunchReset {
		return errors.New("update NXKit Companion to manage installed versions")
	}
	if revision == s.catalogResult && revision == s.catalogRequest && s.catalogWarning == "" {
		for _, t := range s.titles {
			if t.ID != id {
				continue
			}
			if action == "reset-version" {
				current, ok := t.InstalledVersion()
				if !ok || current != expected.Keep {
					break
				}
				s.note(fmt.Sprintf("Resetting required version for %s to v%d", id, current.Version))
			} else {
				plan, ok := t.RollbackPlan()
				if !ok || plan != expected {
					break
				}
				s.note(fmt.Sprintf("Removing update v%d for %s, keeping v%d", plan.Remove.Version, id, plan.Keep.Version))
			}
			name := t.Name
			if name == "" {
				name = t.ID
			}
			s.job = Job{ID: s.job.ID + 1, Action: action, Name: name, Target: id, State: "queued", Versions: expected}
			return nil
		}
	}
	return errors.New("refresh the installed title list and check the versions again")
}

// AnswerLaunchWarning applies only to the exact check currently awaiting input.
func (s *Session) AnswerLaunchWarning(id uint64, code string, remove bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || !s.connected() || s.job.ID != id || code == "" || code != s.job.LaunchWarning || !s.job.Active() {
		return
	}
	s.job.launchReply = "restore-update"
	if remove {
		s.job.launchReply = "remove-update"
	}
	s.job.LaunchWarning = ""
	s.note("Launch check " + code + " · " + s.job.launchReply)
}
