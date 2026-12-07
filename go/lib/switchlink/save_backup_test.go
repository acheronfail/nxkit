package switchlink

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	testSaveTitle = "0100000000000001"
	testSaveUser  = "00000000000000010000000000000002"
	testNewUser   = "00000000000000030000000000000004"
)

func testBackup(t *testing.T, path string) []byte {
	t.Helper()
	var body bytes.Buffer
	put := func(value any) { require.NoError(t, binary.Write(&body, binary.LittleEndian, value)) }
	put(uint64(0x0100000000000001))
	put(uint64(1))
	put(uint64(2))
	put(uint64(0x2000))
	put(uint64(0x2000))
	put(uint16(len("files")))
	put(^uint64(0))
	body.WriteString("files")
	put(uint16(len(path)))
	put(uint64(len("game data")))
	body.WriteString(path)
	body.WriteString("game data")
	put(uint16(0))
	var header [12]byte
	copy(header[:], "NXKSAVE1")
	binary.LittleEndian.PutUint32(header[8:], 1)
	backup := append(header[:], body.Bytes()...)
	digest := sha256.Sum256(body.Bytes())
	return append(backup, digest[:]...)
}

func TestSaveBackupValidation(t *testing.T) {
	data := testBackup(t, "files/sav.dat")
	entries, err := decodeSaveBackup(bytes.NewReader(data))
	require.NoError(t, err)
	require.Equal(t, []SaveEntry{{TitleID: testSaveTitle, ProfileID: testSaveUser}}, entries)
	_, err = decodeSaveBackup(bytes.NewReader(testBackup(t, "files/../other.dat")))
	require.ErrorContains(t, err, "unsafe path")
	_, err = decodeSaveBackup(bytes.NewReader(testBackup(t, "other/sav.dat")))
	require.ErrorContains(t, err, "missing parent directory")
	_, err = decodeSaveBackup(bytes.NewReader(data[:len(data)-1]))
	require.Error(t, err)
	_, err = decodeSaveBackup(bytes.NewReader(append(bytes.Clone(data), 0)))
	require.ErrorContains(t, err, "unexpected data")
	data[len(data)-1] ^= 1
	_, err = decodeSaveBackup(bytes.NewReader(data))
	require.ErrorContains(t, err, "checksum mismatch")
}

func TestRestoreSaveProfileMapping(t *testing.T) {
	inventory := SaveInventory{Profiles: []SaveProfile{{ID: testSaveUser}, {ID: testNewUser}}}
	entries := []SaveEntry{{TitleID: testSaveTitle, ProfileID: SharedSaveProfile}, {TitleID: testSaveTitle, ProfileID: testSaveUser}}
	require.NoError(t, inventory.checkRestoreProfiles(entries, AllSaves))
	require.NoError(t, inventory.checkRestoreProfiles(entries, testNewUser))
	require.ErrorContains(t, inventory.checkRestoreProfiles(entries[:1], testNewUser), "only shared saves")
	entries = append(entries, SaveEntry{TitleID: testSaveTitle, ProfileID: testNewUser})
	require.NoError(t, inventory.checkRestoreProfiles(entries, AllSaves))
	require.ErrorContains(t, inventory.checkRestoreProfiles(entries, testNewUser), "multiple users")
}

func TestSaveExportAndRestoreSession(t *testing.T) {
	s, mux, err := newSession()
	require.NoError(t, err)
	t.Cleanup(s.Close)
	dir := t.TempDir()
	destination := filepath.Join(dir, "saves.nxksave")
	old := []byte("previous backup")
	require.NoError(t, os.WriteFile(destination, old, 0600))
	assertFile := func(want []byte) {
		t.Helper()
		got, err := os.ReadFile(destination)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
	base := "/v1/session/" + s.token
	request := func(method, path, body, byteRange string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if byteRange != "" {
			r.Header.Set("Range", byteRange)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	post := func(path, body string) *httptest.ResponseRecorder {
		return request(http.MethodPost, base+path, body, "")
	}
	poll := func() string { return request(http.MethodGet, base+"/poll", "", "").Body.String() }
	require.ErrorContains(t, s.ExportSaves(destination, AllSaves, AllSaves), "connect a Switch")
	require.Equal(t, 200, request(http.MethodPost, "/v1/pair/"+s.pairCode, "protocol=1&version=1.14&saves=1", "").Code)
	require.Equal(t, "saves 1", poll())
	inventory := "ok\nprofile\t" + testNewUser + "\tNew user\nsave\t" + testSaveTitle + "\t" + testNewUser + "\n"
	require.Equal(t, 204, post("/saves/1", inventory).Code)
	require.Equal(t, "catalog 1", poll())
	require.ErrorContains(t, s.ExportSaves(destination, AllSaves, testSaveUser), "no saves")

	backup := testBackup(t, "files/sav.dat")
	terminal := fmt.Sprintf("state=complete&written=%d&backup_hash=%x", len(backup), sha256.Sum256(backup))
	require.NoError(t, s.ExportSaves(destination, AllSaves, AllSaves))
	require.Equal(t, "save-export 1 * *", poll())
	require.Equal(t, 200, post("/jobs/1/status", "state=running").Code)
	require.Equal(t, 409, post("/jobs/1/backup/1", string(backup)).Code)
	require.Equal(t, 204, post("/jobs/1/backup/0", "incomplete").Code)
	assertFile(old)
	rejected := post("/jobs/1/status", terminal)
	require.Equal(t, 200, rejected.Code)
	require.Equal(t, "backup-failed", rejected.Body.String())
	require.Equal(t, "backup-failed", post("/jobs/1/status", terminal).Body.String(), "a repeated result gets the same acknowledgement")
	require.Equal(t, "failed", s.Snapshot().Job.State)
	assertFile(old)
	files, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, files, 1, "failed transfer removes the temporary file")

	require.NoError(t, s.ExportSaves(destination, testSaveTitle, testNewUser))
	require.Equal(t, "save-export 2 "+testSaveTitle+" "+testNewUser, poll())
	require.Equal(t, 200, post("/jobs/2/status", "state=running").Code)
	require.Equal(t, 204, post("/jobs/2/backup/0", string(backup[:5])).Code)
	require.Equal(t, 204, post("/jobs/2/backup/5", string(backup[5:])).Code)
	assertFile(old)
	require.Equal(t, 200, post("/jobs/2/status", terminal).Code)
	require.Equal(t, "complete", s.Snapshot().Job.State)
	assertFile(backup)

	archive, err := ReadSaveBackup(destination)
	require.NoError(t, err)
	require.ErrorContains(t, s.RestoreSaves(archive, AllSaves), "missing")
	require.NoError(t, s.RestoreSaves(archive, testNewUser))
	require.Equal(t, fmt.Sprintf("save-restore 3 %d\n%s", len(backup), testNewUser), poll())
	require.Equal(t, 200, post("/jobs/3/status", "state=running").Code)
	reply := request(http.MethodGet, base+"/jobs/3/package", "", fmt.Sprintf("bytes=0-%d", len(backup)-1))
	require.Equal(t, 206, reply.Code)
	require.Equal(t, backup, reply.Body.Bytes())
	require.Equal(t, 200, post("/jobs/3/status", "state=complete").Code)
	require.Equal(t, "saves 2", poll())
	require.Equal(t, 204, post("/saves/2", inventory).Code)

	require.NoError(t, s.ExportSaves(destination, AllSaves, testNewUser))
	require.Equal(t, "save-export 4 * "+testNewUser, poll())
	require.Equal(t, 200, post("/jobs/4/status", "state=running").Code)
	s.Cancel()
	require.Equal(t, 409, post("/jobs/4/backup/0", string(backup)).Code)
	require.Equal(t, 200, post("/jobs/4/status", "state=canceled").Code)
	assertFile(backup)
}
