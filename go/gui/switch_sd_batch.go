package gui

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/acheronfail/nxkit/lib/switchlink"
)

// The companion runs one job at a time. Only continue a batch after the
// same session confirms completion of the preceding job.
type sdBatch struct {
	session   *switchlink.Session
	id        uint64
	remaining []func() error
	total     int
	report    func(string)
}

func (t *switchTools) startBatch(jobs []func() error, report func(string)) {
	if len(jobs) == 0 || t.session == nil || t.batch != nil {
		return
	}
	t.batch = &sdBatch{session: t.session, remaining: jobs, total: len(jobs), report: report}
	t.update()
}
func (t *switchTools) advanceBatch() {
	q := t.batch
	if q == nil {
		return
	}
	job := t.snapshot.Job
	if t.session != q.session || q.id != 0 && job.ID != q.id {
		t.batch = nil
		q.report("Transfer queue stopped because the session changed.")
		return
	}
	if job.Active() {
		return
	}
	if q.id != 0 && job.State != "complete" {
		t.batch = nil
		q.report(fmt.Sprintf("Stopped after %d of %d items.", q.total-len(q.remaining)-1, q.total))
		return
	}
	if len(q.remaining) == 0 {
		t.batch = nil
		q.report(fmt.Sprintf("Copied %d items.", q.total))
		return
	}
	if !t.snapshot.Connected {
		return
	}
	if err := q.remaining[0](); err != nil {
		t.batch = nil
		q.report("Transfer stopped. " + err.Error())
		return
	}
	q.remaining = q.remaining[1:]
	t.snapshot = t.session.Snapshot()
	q.id = t.snapshot.Job.ID
	q.report(fmt.Sprintf("Copying %d of %d…", q.total-len(q.remaining), q.total))
}

func (t *switchTools) downloadBatch(parent string, revision uint64, items []browserEntry, report func(string)) {
	s := t.session
	if s == nil || parent == "" {
		return
	}
	for _, item := range items {
		if item.dir || !safeExportName(item.name) {
			report("Select files with valid local names.")
			return
		}
	}
	folder, err := os.MkdirTemp(parent, "NXKit export-")
	if err != nil {
		report(err.Error())
		return
	}
	var jobs []func() error
	for _, item := range items {
		jobs = append(jobs, func() error {
			target := filepath.Join(folder, item.name)
			if _, err := os.Lstat(target); !os.IsNotExist(err) {
				return fmt.Errorf("destination already exists: %s", target)
			}
			return s.DownloadSDFile(revision, item.name, target)
		})
	}
	t.startBatch(jobs, func(msg string) { report(msg + " " + folder) })
}
