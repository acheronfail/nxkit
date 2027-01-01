package gui

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/acheronfail/nxkit/lib/keys"
	"github.com/acheronfail/nxkit/lib/switchlink"
)

// Only the first file is opened for inspection. The console still receives
// exactly one job at a time and checks space again after each installation.
type installQueue struct {
	files       []string
	sizes       map[string]int64
	target      string
	completed   int
	lastName    string
	failure     string
	running     bool
	session     *switchlink.Session
	jobID       uint64
	inspected   string
	checking    bool
	checked     firmwareCheck
	checkedKeys *keys.Keys
	cancel      context.CancelFunc
	confirmOpen bool
	retry       bool
}

func (q *installQueue) head() string {
	if len(q.files) == 0 {
		return ""
	}
	return q.files[0]
}

func (q *installQueue) add(paths []string) string {
	var issues []string
	for _, path := range paths {
		path = filepath.Clean(path)
		if filepath.Base(path) == "00" {
			for _, ext := range switchlink.Extensions {
				if strings.EqualFold(filepath.Ext(filepath.Dir(path)), ext) {
					path = filepath.Dir(path)
					break
				}
			}
		}
		if slices.Contains(q.files, path) {
			issues = append(issues, filepath.Base(path)+" is already in the list.")
			continue
		}
		pkg, err := switchlink.OpenPackage(path)
		if err != nil {
			issues = append(issues, filepath.Base(path)+" — "+err.Error())
			continue
		}
		if q.sizes == nil {
			q.sizes = make(map[string]int64)
		}
		q.sizes[path] = pkg.Size()
		pkg.Close()
		if len(q.files) == 0 {
			q.completed = 0
			q.lastName = ""
			q.failure = ""
			q.retry = false
		}
		q.files = append(q.files, path)
	}
	if len(issues) > 1 {
		return fmt.Sprintf("%s (+%d more skipped)", issues[0], len(issues)-1)
	}
	return strings.Join(issues, "")
}

func (q *installQueue) check(deps toolsTabDependencies, update func()) {
	if q.cancel != nil {
		q.cancel()
		q.cancel = nil
	}
	q.checked, q.checking = firmwareCheck{}, false
	q.inspected = ""
	path := q.head()
	if path == "" {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	q.cancel = cancel
	keyset := packageKeys()
	q.checkedKeys, q.checking = keyset, true
	go func() {
		result := checkPackageFirmware(ctx, path, keyset)
		if ctx.Err() != nil {
			return
		}
		deps.updateUI(func() {
			if ctx.Err() == nil && q.head() == path {
				q.checked, q.checking = result, false
				update()
			}
		})
	}()
}

func (q *installQueue) stop(message string) {
	q.running = false
	q.failure = message
}

func (q *installQueue) finish(job switchlink.Job) {
	q.jobID = 0
	if job.State != "complete" {
		q.retry = true
		title := "Install failed"
		switch job.State {
		case "partial":
			title = "Check the installation"
		case "canceled":
			title = "Install canceled"
		}
		if job.Message != "" && job.Message != title {
			if strings.HasPrefix(job.Message, title) {
				title = job.Message
			} else {
				title += ". " + job.Message
			}
		}
		q.stop(title)
		return
	}
	q.completed++
	q.lastName = filepath.Base(q.head())
	delete(q.sizes, q.head())
	q.files = q.files[1:]
	q.retry = false
	q.failure = ""
	if len(q.files) == 0 {
		q.running = false
	}
}

func (q *installQueue) shortfall(s switchlink.Snapshot) uint64 {
	if !s.Device.Storage {
		return 0
	}
	if q.target == "nand" {
		return estimatedSpaceShortfall(s.Storage.Internal, s.Inspection.Internal)
	}
	return estimatedSpaceShortfall(s.Storage.SD, s.Inspection.SD)
}

// Advance before rendering so every Switch tool sees the same job. Only a
// successful result from this session can start the next queued file.
func (q *installQueue) advance(t *switchTools, deps toolsTabDependencies) {
	s := t.snapshot
	if q.session != t.session {
		if q.jobID != 0 {
			q.stop("Connection closed. Check installed titles before retrying.")
			q.retry = true
		}
		q.session, q.jobID, q.running, q.inspected = t.session, 0, false, ""
	}
	if !s.Connected || (q.jobID == 0 && s.Job.Active()) {
		q.running = false
	}
	if q.jobID != 0 {
		if s.Job.ID != q.jobID || s.Job.Action != "install" {
			q.stop("Check the previous install before continuing.")
			q.jobID = 0
			q.retry = true
			q.check(deps, t.update)
		} else if !s.Job.Active() {
			q.finish(s.Job)
			q.check(deps, t.update)
		}
	}
	if q.jobID != 0 || q.session == nil || !s.Connected || s.Job.Active() {
		return
	}
	if q.head() == "" {
		if s.Inspection.Pending || s.Inspection.SD.Known || s.Inspection.Internal.Known || s.Inspection.Warning != "" {
			q.session.ClearInspection()
			q.inspected = ""
			t.snapshot = q.session.Snapshot()
		}
		return
	}
	if q.checkedKeys != packageKeys() {
		q.check(deps, t.update)
	}
	if s.Device.Storage && q.inspected != q.head() {
		if err := q.session.InspectPackage(q.head()); err != nil {
			q.session.ClearInspection()
			t.snapshot = q.session.Snapshot()
			q.stop(err.Error())
			return
		}
		q.inspected = q.head()
		t.snapshot = q.session.Snapshot()
		return
	}
	if !q.running || q.checking || s.Inspection.Pending || q.confirmOpen {
		return
	}
	if q.shortfall(s) > 0 {
		q.running = false
		return
	}
	q.start(t)
}

func (q *installQueue) start(t *switchTools) {
	session, path, target, check := t.session, q.head(), q.target, q.checked
	if session == nil || path == "" || q.checking || q.confirmOpen || q.jobID != 0 {
		return
	}
	q.running = true
	q.failure = ""
	install := func(confirmed string) {
		if !q.running || t.session != session || q.head() != path || q.target != target || q.checking || q.checked != check {
			q.running = false
			return
		}
		if err := session.InstallWithFirmwareConfirmation(path, target, confirmed); err != nil {
			q.stop(err.Error())
			return
		}
		t.snapshot = session.Snapshot()
		q.jobID = t.snapshot.Job.ID
	}
	if _, warn := check.status(t.snapshot.Device.Firmware); warn {
		q.confirmOpen = true
		required := check.required.String()
		confirmFirmware(filepath.Base(path), required, t.snapshot.Device.Firmware, func(ok bool) {
			q.confirmOpen = false
			if ok {
				install(required)
			} else {
				q.running = false
			}
			t.update()
		})
	} else {
		install("")
	}
}
