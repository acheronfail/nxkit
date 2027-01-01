package switchlink

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

type Space struct {
	Free, Capacity uint64
}

type StorageInfo struct {
	SD, Internal Space
}

// SpaceEstimate bounds the missing content before the installer can read the CNMTs.
type SpaceEstimate struct {
	Minimum, Maximum uint64
	Known            bool
}

type PackageInspection struct {
	Revision     uint64
	Pending      bool
	SD, Internal SpaceEstimate
	Warning      string
}

type FolderListing struct {
	Revision uint64
	Pending  bool
	Path     string
	Names    []string
	Entries  []SDEntry
	Error    string
}

type SDEntry struct {
	Name           string
	IsFolder       bool
	Size, Modified int64
}

func ValidSDFolder(path string) bool { return path == "" || validSDPath(path) }

func (s *Session) InspectPackage(path string) error {
	pkg, err := OpenPackage(path)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.connected() || !s.device.Storage || s.job.Active() {
		pkg.Close()
		return errors.New("connect an idle Switch with an updated companion")
	}
	if s.inspectPkg != nil {
		s.inspectPkg.Close()
	}
	s.inspectPkg = pkg
	s.inspection = PackageInspection{Revision: s.inspection.Revision + 1, Pending: true}
	return nil
}

// ClearInspection releases the package and invalidates late inspection replies.
func (s *Session) ClearInspection() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inspectPkg != nil {
		s.inspectPkg.Close()
		s.inspectPkg = nil
		s.inspection = PackageInspection{Revision: s.inspection.Revision + 1}
	}
}

func (s *Session) BrowseFolders(path string) error {
	if !ValidSDFolder(path) {
		return errors.New("invalid SD folder path")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.connected() || !(s.device.Storage || s.device.SDFiles) || s.job.Active() {
		return errors.New("connect an idle Switch with an updated companion")
	}
	s.folders = FolderListing{Revision: s.folders.Revision + 1, Pending: true, Path: path}
	return nil
}

func readSpace(r *http.Request, target string) Space {
	free, freeErr := strconv.ParseUint(r.PostFormValue(target), 10, 63)
	capacity, capacityErr := strconv.ParseUint(r.PostFormValue(target+"_capacity"), 10, 63)
	if freeErr != nil || capacityErr != nil || capacity == 0 || free > capacity {
		return Space{}
	}
	return Space{Free: free, Capacity: capacity}
}

func readEstimate(r *http.Request, target string) SpaceEstimate {
	minimum, minErr := strconv.ParseUint(r.PostFormValue(target+"_min"), 10, 63)
	maximum, maxErr := strconv.ParseUint(r.PostFormValue(target+"_max"), 10, 63)
	if minErr != nil || maxErr != nil || minimum > maximum {
		return SpaceEstimate{}
	}
	return SpaceEstimate{Minimum: minimum, Maximum: maximum, Known: true}
}

func (s *Session) reportStorage(w http.ResponseWriter, r *http.Request) {
	if !parseForm(w, r) {
		return
	}
	s.mu.Lock()
	s.storage = StorageInfo{SD: readSpace(r, "sd"), Internal: readSpace(r, "nand")}
	s.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (s *Session) serveInspectionPackage(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseUint(r.PathValue("id"), 10, 64)
	s.mu.Lock()
	pkg := s.inspectPkg
	valid := pkg != nil && id == s.inspection.Revision && s.inspection.Pending
	s.mu.Unlock()
	if !valid {
		http.NotFound(w, r)
		return
	}
	serveSelectedPackage(w, r, pkg, fmt.Sprintf("\"inspection-%d\"", id))
}

func (s *Session) reportInspection(w http.ResponseWriter, r *http.Request) {
	if !parseForm(w, r) {
		return
	}
	id, _ := strconv.ParseUint(r.PathValue("id"), 10, 64)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inspection.Pending && id == s.inspection.Revision {
		s.inspection = PackageInspection{Revision: id, SD: readEstimate(r, "sd"),
			Internal: readEstimate(r, "nand"), Warning: oneLine(r.PostFormValue("error"), 180)}
		if !s.inspection.SD.Known && !s.inspection.Internal.Known && s.inspection.Warning == "" {
			s.inspection.Warning = "Could not estimate the required space"
		}
		if sd := readSpace(r, "sd"); sd.Capacity != 0 {
			s.storage.SD = sd
		}
		if internal := readSpace(r, "nand"); internal.Capacity != 0 {
			s.storage.Internal = internal
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Session) reportFolders(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 256<<10+256))
	if err != nil {
		http.Error(w, "Unreadable folder listing", http.StatusBadRequest)
		return
	}
	status, entries, _ := strings.Cut(string(body), "\n")
	id, _ := strconv.ParseUint(r.PathValue("id"), 10, 64)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.folders.Pending && id == s.folders.Revision {
		s.folders.Pending = false
		if status != "ok" {
			s.folders.Error = "Could not list this SD card folder."
			if s.device.SDFiles && status == "error" && entries != "" {
				s.folders.Error = oneLine(entries, 160)
			}
		} else if s.device.SDFiles {
			prefix := s.folders.Path
			if prefix != "" {
				prefix += "/"
			}
			for line := range strings.SplitSeq(entries, "\n") {
				kind, name, ok := strings.Cut(line, "\t")
				if line == "" {
					continue
				}
				entry := SDEntry{IsFolder: kind == "d"}
				if s.device.SDManage {
					size, rest, hasSize := strings.Cut(name, "\t")
					modified, leaf, hasDate := strings.Cut(rest, "\t")
					var se, me error
					entry.Size, se = strconv.ParseInt(size, 10, 64)
					entry.Modified, me = strconv.ParseInt(modified, 10, 64)
					ok = ok && hasSize && hasDate && se == nil && me == nil && entry.Size >= 0 && entry.Modified >= 0
					name = leaf
				}
				if !ok || (kind != "d" && kind != "f") || strings.Contains(name, "/") || !validSDPath(prefix+name) {
					if s.device.SDManage {
						s.folders.Error = "Incomplete SD folder listing. Refresh the folder."
						s.folders.Entries = nil
						break
					}
					continue
				}
				entry.Name = name
				s.folders.Entries = append(s.folders.Entries, entry)
			}
			slices.SortFunc(s.folders.Entries, func(a, b SDEntry) int {
				if a.IsFolder != b.IsFolder {
					if a.IsFolder {
						return -1
					}
					return 1
				}
				return strings.Compare(a.Name, b.Name)
			})
			s.folders.Entries = slices.Compact(s.folders.Entries)
		} else {
			for name := range strings.SplitSeq(entries, "\n") {
				if validSDPath(name) && !strings.Contains(name, "/") {
					s.folders.Names = append(s.folders.Names, name)
				}
			}
			slices.Sort(s.folders.Names)
			s.folders.Names = slices.Compact(s.folders.Names)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}
