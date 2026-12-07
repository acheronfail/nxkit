package switchlink

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	SaveBackupExtension = ".nxksave"
	AllSaves            = "*"
	SharedSaveProfile   = "00000000000000000000000000000000"
	saveBackupMagic     = "NXKSAVE1"
	maxSaveCount        = 32768
	maxSaveEntries      = 200000
)

type SaveEntry struct {
	TitleID   string
	ProfileID string
}

type SaveProfile struct {
	ID   string
	Name string
}

type SaveInventory struct {
	Revision uint64
	Pending  bool
	Error    string
	Profiles []SaveProfile
	Entries  []SaveEntry
}

type SaveBackup struct {
	entries []SaveEntry
	path    string
	file    os.FileInfo
}

func (b SaveBackup) Entries() []SaveEntry { return slices.Clone(b.entries) }

func validSaveID(id string, length int) bool {
	return len(id) == length && !strings.ContainsFunc(id, func(c rune) bool {
		return !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f')
	})
}

func validSaveTitle(id string) bool {
	return validSaveID(id, 16) && id != "0000000000000000"
}

func (s SaveEntry) Matches(title, profile string) bool {
	return (title == AllSaves || s.TitleID == title) && (profile == AllSaves || s.ProfileID == profile)
}

func decodeSaveInventory(r io.Reader) (SaveInventory, error) {
	var result SaveInventory
	seenProfiles := make(map[string]bool)
	seenEntries := make(map[SaveEntry]bool)
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 256), 512)
	if !scanner.Scan() {
		return result, errors.New("missing save inventory")
	}
	if message, ok := strings.CutPrefix(scanner.Text(), "error\t"); ok {
		result.Error = oneLine(message, 240)
		return result, nil
	}
	if scanner.Text() != "ok" {
		return result, errors.New("invalid save inventory")
	}
	for scanner.Scan() {
		fields := strings.Split(scanner.Text(), "\t")
		if len(fields) != 3 {
			return result, errors.New("invalid save inventory record")
		}
		switch fields[0] {
		case "profile":
			id := fields[1]
			if !validSaveID(id, 32) || id == SharedSaveProfile || seenProfiles[id] || len(result.Profiles) >= 8 {
				return result, errors.New("invalid save profile")
			}
			seenProfiles[id] = true
			result.Profiles = append(result.Profiles, SaveProfile{ID: id, Name: oneLine(strings.ToValidUTF8(fields[2], "�"), 64)})
		case "save":
			entry := SaveEntry{TitleID: fields[1], ProfileID: fields[2]}
			if !validSaveTitle(entry.TitleID) || !validSaveID(entry.ProfileID, 32) || seenEntries[entry] || len(result.Entries) >= maxSaveCount {
				return result, errors.New("invalid save entry")
			}
			seenEntries[entry] = true
			result.Entries = append(result.Entries, entry)
		default:
			return result, errors.New("unknown save inventory record")
		}
	}
	return result, scanner.Err()
}

// ReadSaveBackup checks the entire backup before any save can be restored.
func ReadSaveBackup(path string) (SaveBackup, error) {
	var backup SaveBackup
	pkg, err := openTransferParts(filepath.Base(path), []string{path}, false)
	if err != nil {
		return backup, err
	}
	defer pkg.Close()
	entries, err := decodeSaveBackup(io.NewSectionReader(pkg, 0, pkg.Size()))
	if err != nil {
		return backup, fmt.Errorf("invalid NXKit save backup: %w", err)
	}
	if err := pkg.CheckUnchanged(); err != nil {
		return backup, err
	}
	info, err := pkg.parts[0].file.Stat()
	if err != nil {
		return backup, err
	}
	return SaveBackup{entries: entries, path: path, file: info}, nil
}

// The wire and disk format start with a magic string and a little-endian save
// count. Each save contains a title ID, two profile ID words, and two capacity
// fields, followed by length-prefixed paths and their file data. A zero path
// length and SHA-256 digest terminate each save so the companion can verify it
// before committing the restore.
func decodeSaveBackup(source io.Reader) ([]SaveEntry, error) {
	r := bufio.NewReaderSize(source, 256<<10)
	var header [12]byte
	if _, err := io.ReadFull(r, header[:]); err != nil || string(header[:8]) != saveBackupMagic {
		return nil, errors.New("unrecognized backup header")
	}
	count := binary.LittleEndian.Uint32(header[8:])
	if count == 0 || count > maxSaveCount {
		return nil, errors.New("invalid number of saves")
	}
	entries := make([]SaveEntry, 0, count)
	seen := make(map[SaveEntry]bool, count)
	buffer := make([]byte, 256<<10)
	for range count {
		entry, err := readBackupEntry(r, buffer)
		if err != nil {
			return nil, err
		}
		if seen[entry] {
			return nil, errors.New("duplicate save")
		}
		seen[entry] = true
		entries = append(entries, entry)
	}
	if _, err := r.ReadByte(); err != io.EOF {
		return nil, errors.New("unexpected data after the last save")
	}
	return entries, nil
}

func readBackupEntry(r io.Reader, buffer []byte) (SaveEntry, error) {
	var key SaveEntry
	digest := sha256.New()
	body := io.TeeReader(r, digest)
	var metadata [40]byte
	if _, err := io.ReadFull(body, metadata[:]); err != nil {
		return key, err
	}
	value := binary.LittleEndian.Uint64
	key.TitleID = fmt.Sprintf("%016x", value(metadata[:]))
	key.ProfileID = fmt.Sprintf("%016x%016x", value(metadata[8:]), value(metadata[16:]))
	if !validSaveTitle(key.TitleID) || value(metadata[24:]) > 1<<50 || value(metadata[32:]) > 1<<50 {
		return key, errors.New("invalid save metadata")
	}
	paths := make(map[string]bool)
	for {
		var length [2]byte
		if _, err := io.ReadFull(body, length[:]); err != nil {
			return key, err
		}
		n := binary.LittleEndian.Uint16(length[:])
		if n == 0 {
			break
		}
		if n > 767 || len(paths) >= maxSaveEntries {
			return key, errors.New("save contains too many entries or an oversized path")
		}
		var sizeBytes [8]byte
		if _, err := io.ReadFull(body, sizeBytes[:]); err != nil {
			return key, err
		}
		if _, err := io.ReadFull(body, buffer[:n]); err != nil {
			return key, err
		}
		path := string(buffer[:n])
		if !validSavePath(path) {
			return key, errors.New("unsafe path in save")
		}
		if _, exists := paths[path]; exists {
			return key, errors.New("duplicate path in save")
		}
		if i := strings.LastIndexByte(path, '/'); i >= 0 && !paths[path[:i]] {
			return key, errors.New("missing parent directory in save")
		}
		size := value(sizeBytes[:])
		dir := size == ^uint64(0)
		paths[path] = dir
		if !dir {
			if size > 1<<50 {
				return key, errors.New("invalid file size in save")
			}
			for remaining := size; remaining > 0; {
				n := min(remaining, uint64(len(buffer)))
				if _, err := io.ReadFull(body, buffer[:n]); err != nil {
					return key, err
				}
				remaining -= n
			}
		}
	}
	var expected [sha256.Size]byte
	if _, err := io.ReadFull(r, expected[:]); err != nil {
		return key, err
	}
	if !bytes.Equal(digest.Sum(nil), expected[:]) {
		return key, errors.New("save checksum mismatch")
	}
	return key, nil
}

func validSavePath(path string) bool {
	if strings.ContainsAny(path, "\\:\x00") {
		return false
	}
	for part := range strings.SplitSeq(path, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}
