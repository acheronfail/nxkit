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
