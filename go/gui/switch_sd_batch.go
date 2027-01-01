package gui

import (
	"fmt"
	"os"
	"path"
	"path/filepath"

	"github.com/acheronfail/nxkit/lib/switchlink"
)

// Files must be queued before subfolders. A download is authorized against
// the current listing, which changes as soon as we browse another folder.
type sdDirectory struct{ source, destination string }
type sdBatch struct {
	session   *switchlink.Session
	id        uint64
	remaining []func() error
	total     int
	report    func(string)
	folders   []sdDirectory
	waiting   uint64
	root      string
	recursive bool
}

func (t *switchTools) startBatch(jobs []func() error, report func(string)) {
	if len(jobs) == 0 || t.session == nil || t.batch != nil {
		return
	}
	t.batch = &sdBatch{session: t.session, remaining: jobs, total: len(jobs), report: report}
	t.update()
}

func (t *switchTools) finishBatch(msg string) {
	q := t.batch
	t.batch = nil
	if q.recursive && t.session == q.session && t.snapshot.Connected && !t.snapshot.Job.Active() {
		if err := t.session.BrowseFolders(q.root); err != nil {
			msg += " " + err.Error()
		}
		t.snapshot = t.session.Snapshot()
	}
	q.report(msg)
}

func (t *switchTools) advanceBatch() {
	q := t.batch
	if q == nil {
		return
	}
	job := t.snapshot.Job
	if t.session != q.session || !t.snapshot.Connected || q.id != 0 && job.ID != q.id {
		t.finishBatch("Transfer queue stopped because the session changed.")
		return
	}
	if job.Active() {
		return
	}
	if q.id != 0 && job.State != "complete" {
		t.finishBatch(fmt.Sprintf("Stopped after %d completed transfers.", q.total-len(q.remaining)-1))
		return
	}
	if q.waiting != 0 {
		f := t.snapshot.Folders
		if f.Revision != q.waiting || f.Path != q.folders[0].source {
			t.finishBatch("The SD folder changed. Copy stopped.")
			return
		}
		if f.Pending {
			return
		}
		if f.Error != "" {
			t.finishBatch("Copy stopped. " + f.Error)
			return
		}
		dir := q.folders[0]
		q.folders = q.folders[1:]
		q.waiting = 0
		for _, e := range f.Entries {
			if err := q.add(dir, f.Revision, e.Name, e.IsFolder); err != nil {
				t.finishBatch(err.Error())
				return
			}
		}
	}
	if len(q.remaining) == 0 {
		if len(q.folders) == 0 {
			t.finishBatch(fmt.Sprintf("Copy complete. %d transfers finished.", q.total))
			return
		}
		dir := q.folders[0]
		if err := os.Mkdir(dir.destination, 0755); err != nil {
			t.finishBatch(err.Error())
			return
		}
		if err := q.session.BrowseFolders(dir.source); err != nil {
			t.finishBatch(err.Error())
			return
		}
		t.snapshot = q.session.Snapshot()
		q.waiting = t.snapshot.Folders.Revision
		q.report("Reading /" + dir.source + "…")
		return
	}
	if err := q.remaining[0](); err != nil {
		t.finishBatch("Transfer stopped. " + err.Error())
		return
	}
	q.remaining = q.remaining[1:]
	t.snapshot = t.session.Snapshot()
	q.id = t.snapshot.Job.ID
	if q.recursive {
		q.report("Copying " + t.snapshot.Job.Target + "…")
	} else {
		q.report(fmt.Sprintf("Copying %d of %d…", q.total-len(q.remaining), q.total))
	}
}

func (q *sdBatch) add(dir sdDirectory, revision uint64, name string, folder bool) error {
	if !safeExportName(name) {
		return fmt.Errorf("cannot save %q as a local filename", name)
	}
	target := filepath.Join(dir.destination, name)
	if folder {
		q.recursive = true
		q.folders = append(q.folders, sdDirectory{path.Join(dir.source, name), target})
		return nil
	}
	q.total++
	q.remaining = append(q.remaining, func() error {
		if _, err := os.Lstat(target); !os.IsNotExist(err) {
			return fmt.Errorf("destination already exists: %s", target)
		}
		return q.session.DownloadSDFile(revision, name, target)
	})
	return nil
}

func (t *switchTools) downloadBatch(parent string, revision uint64, items []browserEntry, report func(string)) {
	s := t.session
	if s == nil || parent == "" || t.batch != nil {
		return
	}
	snapshot := s.Snapshot()
	if snapshot.Folders.Revision != revision || snapshot.Job.Active() || !snapshot.Connected {
		report("Refresh the SD folder and try again.")
		return
	}
	folder, err := os.MkdirTemp(parent, "NXKit export-")
	if err != nil {
		report(err.Error())
		return
	}
	q := &sdBatch{session: s, root: snapshot.Folders.Path, report: func(msg string) { report(msg + " " + folder) }}
	for _, item := range items {
		if err := q.add(sdDirectory{q.root, folder}, revision, item.name, item.dir); err != nil {
			q.report(err.Error())
			return
		}
	}
	t.batch = q
	t.update()
}
