package switchlink

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
)

const incomingFileChunk = 512 << 10

type incomingFile struct {
	file        *os.File
	destination string
	previous    os.FileInfo
	digest      hash.Hash
	size        uint64
}

func (s *Session) stageIncomingFile(path, pattern string) error {
	previous, err := os.Lstat(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if previous != nil && !previous.Mode().IsRegular() {
		return errors.New("choose a regular file as the destination")
	}
	file, err := os.CreateTemp(filepath.Dir(path), pattern)
	if err != nil {
		return err
	}
	s.incoming = &incomingFile{file: file, destination: path, previous: previous, digest: sha256.New()}
	return nil
}

func (s *Session) closeIncomingFile() {
	if transfer := s.incoming; transfer != nil {
		transfer.file.Close()
		os.Remove(transfer.file.Name())
		s.incoming = nil
	}
}

func (s *Session) receiveFileChunk(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseUint(r.PathValue("id"), 10, 64)
		offset, err := strconv.ParseUint(r.PathValue("offset"), 10, 64)
		if err != nil {
			http.Error(w, "Invalid file offset", http.StatusBadRequest)
			return
		}
		chunk, err := io.ReadAll(http.MaxBytesReader(w, r.Body, incomingFileChunk))
		if err != nil || len(chunk) == 0 {
			http.Error(w, "Invalid file chunk", http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		transfer := s.incoming
		if s.closed || id != s.job.ID || s.job.Action != action || s.job.State != "running" || transfer == nil {
			http.NotFound(w, r)
			return
		}
		if s.job.Canceling {
			http.Error(w, "Transfer canceled", http.StatusConflict)
			return
		}
		if offset != transfer.size || transfer.size+uint64(len(chunk)) > 1<<50 {
			http.Error(w, "Unexpected file offset or size", http.StatusConflict)
			return
		}
		if _, err := transfer.file.Write(chunk); err != nil {
			s.closeIncomingFile()
			http.Error(w, "Could not write the file on the computer", http.StatusInsufficientStorage)
			return
		}
		transfer.digest.Write(chunk)
		transfer.size += uint64(len(chunk))
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Session) publishIncomingFile(size uint64, digest string) error {
	transfer := s.incoming
	if transfer == nil || transfer.size != size || !sameSecret(hex.EncodeToString(transfer.digest.Sum(nil)), digest) {
		return errors.New("the transfer could not be verified")
	}
	if err := transfer.file.Sync(); err != nil {
		return fmt.Errorf("flush file: %w", err)
	}
	if err := transfer.file.Close(); err != nil {
		return fmt.Errorf("close file: %w", err)
	}
	current, err := os.Lstat(transfer.destination)
	if transfer.previous == nil {
		if !errors.Is(err, os.ErrNotExist) {
			return errors.New("the destination changed during the transfer")
		}
	} else if err != nil || !os.SameFile(current, transfer.previous) || current.Size() != transfer.previous.Size() ||
		!current.ModTime().Equal(transfer.previous.ModTime()) {
		return errors.New("the destination changed during the transfer")
	}
	if err := os.Rename(transfer.file.Name(), transfer.destination); err != nil {
		return fmt.Errorf("save file: %w", err)
	}
	s.incoming = nil
	return nil
}
