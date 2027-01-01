// Package switchlink runs the USB and LAN sessions shared by NXKit's Switch tools.
package switchlink

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	protocol     = "1"
	wifiPort     = "49827"
	onlineFor    = 15 * time.Second
	maxCatalog   = 8 << 20
	maxEventBody = 4096

	// Allow several 500 ms polls without blocking the desktop UI.
	disconnectGrace = 2 * time.Second
)

type Device struct {
	Version     string
	Firmware    string
	Mode        string
	FileCopy    bool
	FileReplace bool
	FolderCopy  bool
	SDFiles     bool
	SDManage    bool
	Storage     bool
	Artwork     bool
	Deletion    bool
	Rollback    bool
	LaunchReset bool
	SaveBackups bool
}

type Job struct {
	ID                uint64
	Action            string
	Name              string
	Target            string
	State             string
	Phase             string
	Message           string
	Diagnostic        string
	Written           uint64
	Total             uint64
	SourceSize        uint64
	Progress          JobProgress
	Canceling         bool
	PendingFirmware   string
	dispatched        bool
	sdSource          string
	Versions          UpdateRollback
	LaunchWarning     string
	launchReply       string
	confirmedFirmware string
}

// JobProgress contains optional measurements from newer companions.
type JobProgress struct {
	Reported                   bool
	Item                       string
	Elapsed, Rate, ReceiveRate uint64
	Received                   uint64
	ContentDone, ContentTotal  uint64
	FilesDone, FilesTotal      uint64
	FreeSpace, Capacity        uint64
}

func (j Job) Active() bool { return j.State == "queued" || j.State == "running" }

type Snapshot struct {
	Transport       string
	USBIssue        string
	USBAccessDenied bool
	Address         string
	PairCode        string
	DiscoveryName   string
	Closed          bool
	Paired          bool
	Connected       bool
	Device          Device
	Titles          []Title
	CatalogRevision uint64
	CatalogPending  bool
	CatalogWarning  string
	ArtworkRevision uint64
	Job             Job
	Diagnostics     string
	Storage         StorageInfo
	Inspection      PackageInspection
	Folders         FolderListing
	Saves           SaveInventory
}

type Session struct {
	transport string
	usbCancel context.CancelFunc
	server    *http.Server
	address   string
	pairCode  string
	token     string
	trust     *pairingIdentity
	pairNonce string

	discovery       *mdnsResponder
	discoveryName   string
	usbIssue        string
	usbAccessDenied bool

	mu             sync.Mutex
	closed         bool
	canDisconnect  bool
	peer           string
	lastSeen       time.Time
	device         Device
	pinWindow      time.Time
	pinFailures    int
	catalogRequest uint64
	catalogResult  uint64
	catalogWarning string
	titles         []Title
	artwork        titleArtwork
	job            Job
	pkg            *Package
	storage        StorageInfo
	inspection     PackageInspection
	inspectPkg     *Package
	folders        FolderListing
	saves          SaveInventory
	incoming       *incomingFile
	events         []string
}

func LANAddresses() ([]string, error) {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	var addresses []string
	for _, addr := range addrs {
		ip, _, err := net.ParseCIDR(addr.String())
		if err == nil && ip.To4() != nil && ip.IsGlobalUnicast() {
			addresses = append(addresses, ip.String())
		}
	}
	slices.Sort(addresses)
	return slices.Compact(addresses), nil
}

func randomHex(n int) (string, error) {
	buffer := make([]byte, n)
	if _, err := rand.Read(buffer); err != nil {
		return "", err
	}
	return hex.EncodeToString(buffer), nil
}

func Start(address string) (*Session, error) {
	ip, err := netip.ParseAddr(address)
	if err != nil || !ip.Is4() || (!ip.IsGlobalUnicast() && !ip.IsLoopback()) {
		return nil, errors.New("select a local IPv4 address")
	}
	session, mux, err := newSession()
	if err != nil {
		return nil, err
	}
	session.trust, err = loadDesktopIdentity()
	if err != nil {
		return nil, fmt.Errorf("load Wi-Fi pairing settings: %w", err)
	}
	session.pairNonce, err = randomHex(16)
	if err != nil {
		return nil, err
	}
	session.pairCode = session.trust.PIN
	// Prefer the same port so a remembered manual address works across sessions.
	listener, err := net.Listen("tcp4", net.JoinHostPort(ip.String(), wifiPort))
	if err != nil {
		listener, err = net.Listen("tcp4", net.JoinHostPort(ip.String(), "0"))
		if err != nil {
			return nil, err
		}
	}
	session.transport = "Wi-Fi"
	session.address = listener.Addr().String()
	session.server = &http.Server{
		Handler: mux, ReadHeaderTimeout: 4 * time.Second, ReadTimeout: 15 * time.Second,
		IdleTimeout: 20 * time.Second, WriteTimeout: 30 * time.Second, MaxHeaderBytes: 8192,
	}
	if !ip.IsLoopback() {
		responder, name, err := startDiscovery(listener.Addr().(*net.TCPAddr))
		if err != nil {
			session.note("mDNS discovery unavailable: " + err.Error())
		} else {
			session.discovery, session.discoveryName = responder, name
		}
	}
	go session.server.Serve(listener)
	return session, nil
}

func newSession() (*Session, *http.ServeMux, error) {
	code, err := randomHex(6)
	if err != nil {
		return nil, nil, err
	}
	token, err := randomHex(16)
	if err != nil {
		return nil, nil, err
	}
	s := &Session{pairCode: code, token: token}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/pair/{code}", s.pair)
	mux.HandleFunc("GET /v1/identity", s.wifiIdentity)
	mux.HandleFunc("POST /v1/wifi/pair", s.wifiPair)
	mux.HandleFunc("GET /v1/session/{token}/poll", s.withPeer(s.poll))
	mux.HandleFunc("POST /v1/session/{token}/disconnect", s.withPeer(s.disconnect))
	mux.HandleFunc("POST /v1/session/{token}/catalog/{revision}", s.withPeer(s.catalog))
	mux.HandleFunc("POST /v1/session/{token}/artwork/{revision}/{title}", s.withPeer(s.reportArtwork))
	mux.HandleFunc("POST /v1/session/{token}/jobs/{id}/status", s.withPeer(s.status))
	mux.HandleFunc("GET /v1/session/{token}/jobs/{id}/package", s.withPeer(s.servePackage))
	mux.HandleFunc("POST /v1/session/{token}/storage", s.withPeer(s.reportStorage))
	mux.HandleFunc("GET /v1/session/{token}/inspect/{id}/package", s.withPeer(s.serveInspectionPackage))
	mux.HandleFunc("POST /v1/session/{token}/inspect/{id}", s.withPeer(s.reportInspection))
	mux.HandleFunc("POST /v1/session/{token}/folders/{id}", s.withPeer(s.reportFolders))
	mux.HandleFunc("POST /v1/session/{token}/saves/{id}", s.withPeer(s.reportSaves))
	mux.HandleFunc("POST /v1/session/{token}/jobs/{id}/backup/{offset}", s.withPeer(s.receiveFileChunk("save-export")))
	mux.HandleFunc("POST /v1/session/{token}/jobs/{id}/file/{offset}", s.withPeer(s.receiveFileChunk("sd-download")))
	return s, mux, nil
}

func (s *Session) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	paired := s.peer != ""
	s.closeDiscovery()
	s.closeJobFiles()
	if s.inspectPkg != nil {
		s.inspectPkg.Close()
		s.inspectPkg = nil
	}
	s.mu.Unlock()
	// The Switch initiates every exchange, including over USB. Keep the
	// transport alive briefly to deliver a final response to its next request.
	if paired && (s.usbCancel != nil || s.server != nil) {
		time.AfterFunc(disconnectGrace, s.stopTransport)
	} else {
		s.stopTransport()
	}
}

func (s *Session) stopTransport() {
	if s.usbCancel != nil {
		s.usbCancel()
	}
	if s.server != nil {
		s.server.Close()
	}
}

func (s *Session) disconnect(w http.ResponseWriter, _ *http.Request) {
	s.Close()
	s.endExchange(w, http.StatusNoContent)
}

func (s *Session) endExchange(w http.ResponseWriter, status int) {
	// USB releases the interface after writing this reply. HTTP Shutdown
	// stops accepting connections but lets the current handler finish.
	w.Header().Set("Connection", "close")
	w.WriteHeader(status)
	if s.server != nil {
		go s.server.Shutdown(context.Background())
	}
}

func (s *Session) closeDiscovery() {
	if s.discovery != nil {
		s.discovery.conn.Close()
		s.discovery = nil
	}
}

func (s *Session) closeJobFiles() {
	s.closeIncomingFile()
	if s.pkg != nil {
		s.pkg.Close()
		s.pkg = nil
	}
}

func (s *Session) connected() bool {
	return !s.closed && s.peer != "" && time.Since(s.lastSeen) < onlineFor
}

func (s *Session) Snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Snapshot{
		Transport: s.transport, USBIssue: s.usbIssue, USBAccessDenied: s.usbAccessDenied,
		Address: s.address, PairCode: s.pairCode, DiscoveryName: s.discoveryName, Closed: s.closed,
		Paired: !s.closed && s.peer != "", Connected: s.connected(), Device: s.device,
		Titles: s.titles, CatalogRevision: s.catalogResult, CatalogPending: s.catalogRequest > s.catalogResult,
		CatalogWarning: s.catalogWarning, Job: s.job, Diagnostics: strings.Join(s.events, "\n"),
		ArtworkRevision: s.artwork.revision,
		Storage:         s.storage, Inspection: s.inspection, Folders: s.folders, Saves: s.saves,
	}
}

func (s *Session) note(message string) {
	const maxEvents = 80
	if len(s.events) == maxEvents {
		copy(s.events, s.events[1:])
		s.events = s.events[:maxEvents-1]
	}
	s.events = append(s.events, time.Now().Format(time.TimeOnly)+" "+message)
}

func (s *Session) RefreshCatalog() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.catalogRequest++
}

func (s *Session) Install(path, target string) error {
	return s.InstallWithFirmwareConfirmation(path, target, "")
}

// InstallWithFirmwareConfirmation scopes a desktop warning acknowledgement to
// one job. A different requirement found by the console needs a fresh decision.
func (s *Session) InstallWithFirmwareConfirmation(path, target, confirmed string) error {
	if target != "sd" && target != "nand" {
		return errors.New("choose SD card or internal storage")
	}
	pkg, err := OpenPackage(path)
	if err != nil {
		return err
	}
	return s.queueJob(pkg, Job{Action: "install", Target: target, confirmedFirmware: confirmed})
}

func (s *Session) queue(pkg *Package, action, target string) error {
	return s.queueJob(pkg, Job{Action: action, Target: target})
}

func (s *Session) queueJob(pkg *Package, job Job) error {
	action := job.Action
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || !s.connected() || s.job.Active() {
		pkg.Close()
		return errors.New("connect a Switch and wait for the current operation to finish")
	}
	if action != "install" && !s.device.FileCopy {
		pkg.Close()
		return errors.New("update NXKit Companion to send files")
	}
	if action == "copy-folder" && !s.device.FolderCopy {
		pkg.Close()
		return errors.New("use NXKit Companion 1.15 or newer to send folders")
	}
	if action == "copy-replace" && !s.device.FileReplace {
		pkg.Close()
		return errors.New("use NXKit Companion 1.19 or newer to overwrite files")
	}
	s.pkg = pkg
	job.ID, job.Name, job.State, job.SourceSize = s.job.ID+1, pkg.Name, "queued", uint64(pkg.Size())
	s.job = job
	s.note(jobLabel(action) + " queued")
	return nil
}

func (s *Session) AnswerFirmwareWarning(id uint64, required string, proceed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.job.ID != id || required == "" || s.job.PendingFirmware != required || s.job.Canceling || !s.job.Active() {
		return
	}
	if proceed {
		s.job.confirmedFirmware = required
	} else {
		s.job.Canceling = true
	}
	s.job.PendingFirmware = ""
}

func (s *Session) Cancel() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.job.Active() {
		return
	}
	if (s.job.Action == "delete" || s.job.Action == "rollback" || s.job.Action == "reset-version" || s.job.Action == "sd-delete" || s.job.sdEdit()) && s.job.dispatched {
		return
	}
	if s.job.dispatched {
		s.job.Canceling = true
	} else {
		s.job.State = "canceled"
		s.closeJobFiles()
	}
	s.note(jobLabel(s.job.Action) + " cancellation requested")
}

func peerIP(r *http.Request) string {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	return host
}

func sameSecret(actual, expected string) bool {
	return subtle.ConstantTimeCompare([]byte(actual), []byte(expected)) == 1
}

func (s *Session) pair(w http.ResponseWriter, r *http.Request) {
	if s.trust != nil || !sameSecret(r.PathValue("code"), s.pairCode) || peerIP(r) == "" {
		http.NotFound(w, r)
		return
	}
	if !parseForm(w, r) {
		return
	}
	if r.PostFormValue("protocol") != protocol {
		http.Error(w, "Install a matching version of the NXKit companion", http.StatusConflict)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	peer := peerIP(r)
	if s.closed || (s.peer != "" && (s.peer != peer || !s.lastSeen.IsZero())) {
		http.Error(w, "Start a new NXKit session", http.StatusConflict)
		return
	}
	if s.peer == "" {
		s.attachPeer(r)
	}
	w.Header().Set("Cache-Control", "no-store")
	fmt.Fprint(w, s.token)
}

func (s *Session) attachPeer(r *http.Request) {
	s.peer = peerIP(r)
	s.canDisconnect = r.PostFormValue("disconnect") == "1"
	s.device = Device{
		Version: oneLine(r.PostFormValue("version"), 48), Firmware: oneLine(r.PostFormValue("firmware"), 48),
		Mode: oneLine(r.PostFormValue("mode"), 24), FileCopy: r.PostFormValue("filecopy") == "1",
		FolderCopy: r.PostFormValue("foldercopy") == "1", FileReplace: r.PostFormValue("filereplace") == "1",
		SDManage: r.PostFormValue("sdmanage") == "1" && r.PostFormValue("sdfiles") == "1",
		SDFiles:  r.PostFormValue("sdfiles") == "1",
		Storage:  r.PostFormValue("storage") == "1",
		Artwork:  r.PostFormValue("artwork") == "1", Deletion: r.PostFormValue("deletion") == "1",
		Rollback:    r.PostFormValue("rollback") == "1",
		LaunchReset: r.PostFormValue("launchreset") == "1",
		SaveBackups: r.PostFormValue("saves") == "1",
	}
	s.catalogRequest++
	if s.device.SaveBackups {
		s.refreshSaves()
	}
	s.note(fmt.Sprintf("Companion %s paired on Horizon %s (%s)", s.device.Version, s.device.Firmware, s.device.Mode))
}

func (s *Session) withPeer(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		valid := s.peer != "" && peerIP(r) == s.peer && sameSecret(r.PathValue("token"), s.token)
		closed, canDisconnect := s.closed, s.canDisconnect
		if valid && !closed {
			s.closeDiscovery()
			s.lastSeen = time.Now()
		}
		s.mu.Unlock()
		// Older companions already leave the session on a 404 from /poll.
		if !valid || (closed && !canDisconnect) {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if closed {
			s.endExchange(w, http.StatusGone)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		next(w, r)
	}
}

func (s *Session) poll(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.closed:
		w.WriteHeader(http.StatusNotFound)
	case s.job.State == "queued":
		s.job.dispatched = true
		switch s.job.Action {
		case "install":
			fmt.Fprintf(w, "install %d %s\n%s", s.job.ID, s.job.Target, oneLine(s.job.Name, 254))
		case "save-export":
			fmt.Fprintf(w, "save-export %d %s", s.job.ID, s.job.Target)
		case "rollback":
			plan := s.job.Versions
			fmt.Fprintf(w, "rollback %d %d %s\n%d %s %d %s %s", s.job.ID, s.catalogResult, s.job.Target, plan.Remove.Version, plan.Remove.Storage, plan.Keep.Version, plan.Keep.Storage, plan.Keep.Kind)
		case "reset-version":
			current := s.job.Versions.Keep
			fmt.Fprintf(w, "reset-version %d %d %s\n%d %s %s", s.job.ID, s.catalogResult, s.job.Target, current.Version, current.Storage, current.Kind)
		case "delete":
			fmt.Fprintf(w, "delete %d %d %s", s.job.ID, s.catalogResult, s.job.Target)
		case "sd-mkdir", "sd-rename", "sd-move":
			fmt.Fprintf(w, "sd-edit %d\n%s\n%s", s.job.ID, s.job.sdSource, s.job.Target)
		case "sd-download", "sd-delete":
			fmt.Fprintf(w, "%s %d\n%s", s.job.Action, s.job.ID, s.job.Target)
		default:
			fmt.Fprintf(w, "%s %d %d\n%s", s.job.Action, s.job.ID, s.pkg.Size(), s.job.Target)
		}
	case s.job.Active():
		w.WriteHeader(http.StatusNoContent)
	case s.folders.Pending:
		command := "folders"
		if s.device.SDFiles {
			command = "sd-list"
			if s.device.SDManage {
				command = "sd-list2"
			}
		}
		fmt.Fprintf(w, "%s %d\n%s", command, s.folders.Revision, s.folders.Path)
	case s.inspection.Pending:
		fmt.Fprintf(w, "inspect %d", s.inspection.Revision)
	case s.saves.Pending:
		fmt.Fprintf(w, "saves %d", s.saves.Revision)
	case s.catalogResult < s.catalogRequest:
		fmt.Fprintf(w, "catalog %d", s.catalogRequest)
	case len(s.artwork.pending) > 0:
		fmt.Fprintf(w, "artwork %d %s", s.catalogResult, s.artwork.pending[len(s.artwork.pending)-1])
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Session) catalog(w http.ResponseWriter, r *http.Request) {
	revision, err := strconv.ParseUint(r.PathValue("revision"), 10, 64)
	if err != nil || revision == 0 {
		http.Error(w, "Invalid catalog revision", http.StatusBadRequest)
		return
	}
	titles, err := decodeCatalog(http.MaxBytesReader(w, r.Body, maxCatalog))
	if err != nil {
		http.Error(w, "Invalid catalog", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if revision <= s.catalogRequest && revision > s.catalogResult {
		s.titles, s.catalogResult = titles, revision
		s.artwork = titleArtwork{revision: s.artwork.revision + 1}
		s.catalogWarning = oneLine(r.Header.Get("X-NXKit-Warning"), 240)
		s.note(fmt.Sprintf("Received %d titles", len(titles)))
		if s.catalogWarning != "" {
			s.note(s.catalogWarning)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func parseForm(w http.ResponseWriter, r *http.Request) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxEventBody)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid request", http.StatusBadRequest)
		return false
	}
	return true
}

func oneLine(s string, limit int) string {
	s = strings.Map(func(r rune) rune {
		if r < ' ' || r == '\x7f' {
			return ' '
		}
		return r
	}, s)
	if len(s) <= limit {
		return s
	}
	return strings.ToValidUTF8(s[:limit], "")
}

func (s *Session) status(w http.ResponseWriter, r *http.Request) {
	if !parseForm(w, r) {
		return
	}
	id, _ := strconv.ParseUint(r.PathValue("id"), 10, 64)
	state := r.PostFormValue("state")
	switch state {
	case "running", "complete", "partial", "failed", "canceled":
	default:
		http.Error(w, "Invalid job state", http.StatusBadRequest)
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if id > 0 && id < s.job.ID && state != "running" {
		// The desktop may already have queued the next package when a console
		// retries delivery of the previous result.
		fmt.Fprint(w, "continue")
		return
	}
	if id == 0 || id != s.job.ID || !s.job.dispatched {
		http.NotFound(w, r)
		return
	}
	if !s.job.Active() {
		// The console retries a terminal status if it missed the response.
		fmt.Fprint(w, s.job.statusReply(state))
		return
	}
	reportedState := state
	message := oneLine(r.PostFormValue("message"), 384)
	if state == "complete" && (s.job.Action == "save-export" || s.job.Action == "sd-download") {
		isBackup := s.job.Action == "save-export"
		label, digestField := "File download", "file_hash"
		if isBackup {
			label, digestField = "Save export", "backup_hash"
		}
		size, sizeErr := strconv.ParseUint(r.PostFormValue("written"), 10, 64)
		if s.job.Canceling {
			state, message = "canceled", label+" canceled"
		} else if sizeErr != nil || (isBackup && size == 0) {
			state, message = "failed", label+" could not be verified."
		} else if err := s.publishIncomingFile(size, r.PostFormValue(digestField)); err != nil {
			state, message = "failed", "Could not save the file. "+err.Error()
		}
	}
	phase := oneLine(r.PostFormValue("phase"), 48)
	if phase != s.job.Phase || state != s.job.State {
		s.note(strings.TrimSpace(jobLabel(s.job.Action) + " " + state + " " + phase))
	}
	s.job.LaunchWarning = ""
	if s.job.Action == "rollback" && state == "running" && phase == "launch-warning" {
		// Retry polls may repeat a decision, but never transfer approval to a different check.
		code, err := strconv.ParseUint(strings.TrimPrefix(message, "0x"), 16, 32)
		if err != nil || code == 0 || len(message) != 10 || !strings.HasPrefix(message, "0x") {
			s.job.launchReply = "restore-update"
		} else if s.job.launchReply == "" {
			s.job.LaunchWarning = message
		} else if message != s.job.Message {
			s.job.launchReply = "restore-update"
		}
	} else {
		s.job.launchReply = ""
	}
	s.job.State, s.job.Phase = state, phase
	s.job.PendingFirmware = ""
	if s.job.Action == "install" && state == "running" && phase == "firmware" && !s.job.Canceling {
		required := oneLine(r.PostFormValue("item"), 32)
		if required == "" {
			s.job.Canceling = true
		} else if required != s.job.confirmedFirmware {
			s.job.PendingFirmware = required
		}
	}
	s.job.Written, _ = strconv.ParseUint(r.PostFormValue("written"), 10, 64)
	s.job.Total, _ = strconv.ParseUint(r.PostFormValue("total"), 10, 64)
	s.job.Message = message
	s.job.Diagnostic = oneLine(r.PostFormValue("diagnostic"), 1024)
	if elapsed, err := strconv.ParseUint(r.PostFormValue("elapsed"), 10, 63); err == nil {
		value := func(key string) uint64 {
			number, err := strconv.ParseUint(r.PostFormValue(key), 10, 63)
			if err != nil {
				return 0
			}
			return number
		}
		contentTotal, filesTotal, capacity := value("content_total"), value("files_total"), value("capacity")
		s.job.Progress = JobProgress{
			Reported: true, Item: oneLine(r.PostFormValue("item"), 80), Elapsed: elapsed,
			Rate: value("rate"), ReceiveRate: value("receive_rate"), Received: value("received"),
			ContentDone: min(value("content_done"), contentTotal), ContentTotal: contentTotal,
			FilesDone: min(value("files_done"), filesTotal), FilesTotal: filesTotal,
			FreeSpace: min(value("free"), capacity), Capacity: capacity,
		}
	}
	if !s.job.Active() {
		s.job.Canceling = false
		s.closeJobFiles()
		if s.job.Action == "save-restore" {
			s.refreshSaves()
		}
		if s.device.SDFiles && s.folders.Revision != 0 {
			switch s.job.Action {
			case "copy", "copy-replace", "copy-folder", "update", "sd-delete", "sd-mkdir", "sd-rename", "sd-move":
				s.folders = FolderListing{Revision: s.folders.Revision + 1, Pending: true, Path: s.folders.Path}
			}
		}
		if s.inspectPkg != nil && s.job.Action == "install" {
			s.inspectPkg.Close()
			s.inspectPkg = nil
			s.inspection = PackageInspection{Revision: s.inspection.Revision + 1}
		}
		if s.job.Action == "delete" || s.job.Action == "rollback" || s.job.Action == "reset-version" || (s.job.Action == "install" && (state == "complete" || state == "partial")) {
			s.catalogRequest++
		}
		if (s.job.Action == "rollback" || s.job.Action == "reset-version") && message != "" {
			s.note(message)
		}
		if s.job.Diagnostic != "" {
			s.note(s.job.Diagnostic)
		}
	}
	fmt.Fprint(w, s.job.statusReply(reportedState))
}

func (s *Session) servePackage(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseUint(r.PathValue("id"), 10, 64)
	s.mu.Lock()
	pkg := s.pkg
	allowed := id == s.job.ID && s.job.State == "running" && pkg != nil
	s.mu.Unlock()
	if !allowed {
		http.NotFound(w, r)
		return
	}
	serveSelectedPackage(w, r, pkg, fmt.Sprintf("\"package-%d\"", id))
}

func serveSelectedPackage(w http.ResponseWriter, r *http.Request, pkg *Package, etag string) {
	if err := pkg.CheckUnchanged(); err != nil {
		http.Error(w, "File source changed or became unavailable", http.StatusPreconditionFailed)
		return
	}
	if r.Header.Get("Range") == "" {
		http.Error(w, "A byte range is required", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("ETag", etag)
	http.ServeContent(w, r, pkg.Name, time.Time{}, io.NewSectionReader(pkg, 0, pkg.Size()))
}
