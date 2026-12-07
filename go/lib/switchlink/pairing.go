package switchlink

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type pairingIdentity struct {
	ID     string `json:"id"`
	PIN    string `json:"pin"`
	Secret string `json:"secret"`
}

var pairingFileLock sync.Mutex

func randomPIN() (string, error) {
	number, err := rand.Int(rand.Reader, big.NewInt(10000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%04d", number.Int64()), nil
}

func loadDesktopIdentity() (*pairingIdentity, error) {
	config, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	return loadPairingIdentity(filepath.Join(config, "NXKit", "switch-pairing.json"))
}

func loadPairingIdentity(path string) (*pairingIdentity, error) {
	pairingFileLock.Lock()
	defer pairingFileLock.Unlock()
	data, err := os.ReadFile(path)
	if err == nil {
		var saved pairingIdentity
		if json.Unmarshal(data, &saved) != nil || !validPairingHex(saved.ID, 16) || !validPairingHex(saved.Secret, 32) ||
			len(saved.PIN) != 4 || strings.ContainsFunc(saved.PIN, func(c rune) bool { return c < '0' || c > '9' }) {
			return nil, errors.New("invalid saved NXKit pairing identity")
		}
		return &saved, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	id, err := randomHex(16)
	if err != nil {
		return nil, err
	}
	pin, err := randomPIN()
	if err != nil {
		return nil, err
	}
	secret, err := randomHex(32)
	if err != nil {
		return nil, err
	}
	saved := &pairingIdentity{ID: id, PIN: pin, Secret: secret}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".switch-pairing-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	writeErr := json.NewEncoder(f).Encode(saved)
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		return nil, errors.Join(writeErr, closeErr)
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return nil, err
	}
	return saved, nil
}

func validPairingHex(text string, bytes int) bool {
	_, err := hex.DecodeString(text)
	return err == nil && len(text) == 2*bytes
}

func pairingMAC(secret, message string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(message))
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *Session) wifiIdentity(w http.ResponseWriter, r *http.Request) {
	if s.trust == nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	fmt.Fprintf(w, "%s\n%s", s.trust.ID, s.pairNonce)
}

func (s *Session) wifiPair(w http.ResponseWriter, r *http.Request) {
	if s.trust == nil {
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
	if peer == "" || s.closed || (s.peer != "" && (s.peer != peer || !s.lastSeen.IsZero())) {
		http.Error(w, "Start a new NXKit session", http.StatusConflict)
		return
	}
	proof := r.PostFormValue("proof")
	reply := s.trust.Secret
	if proof != "" {
		if !sameSecret(proof, pairingMAC(s.trust.Secret, "NXKit Wi-Fi client "+s.pairNonce)) {
			http.Error(w, "Remembered pairing was rejected", http.StatusUnauthorized)
			return
		}
		reply = pairingMAC(s.trust.Secret, "NXKit Wi-Fi server "+s.pairNonce+" "+s.token)
	} else {
		now := time.Now()
		if !now.Before(s.pinWindow) {
			s.pinWindow, s.pinFailures = now.Add(time.Minute), 0
		}
		if s.pinFailures >= 5 {
			http.Error(w, "Too many attempts. Wait one minute to try again.", http.StatusTooManyRequests)
			return
		}
		if !sameSecret(r.PostFormValue("pin"), s.trust.PIN) {
			s.pinFailures++
			http.Error(w, "Incorrect pairing code", http.StatusUnauthorized)
			return
		}
	}
	if s.peer == "" {
		s.attachPeer(r)
	}
	w.Header().Set("Cache-Control", "no-store")
	fmt.Fprintf(w, "%s\n%s", s.token, reply)
}
