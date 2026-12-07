package switchlink

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWiFiPairingRemembersDesktopAcrossSessions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "NXKit", "switch-pairing.json")
	identity, err := loadPairingIdentity(path)
	require.NoError(t, err)
	require.Regexp(t, "^[0-9]{4}$", identity.PIN)
	stored, err := loadPairingIdentity(path)
	require.NoError(t, err)
	require.Equal(t, identity, stored)

	newWiFi := func(nonce string) (*Session, *http.ServeMux) {
		s, mux, err := newSession()
		require.NoError(t, err)
		s.trust = stored
		s.pairNonce = nonce
		s.pairCode = stored.PIN
		t.Cleanup(s.Close)
		return s, mux
	}
	request := func(mux *http.ServeMux, method, route, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, route, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, r)
		return rec
	}

	first, mux := newWiFi(strings.Repeat("a", 32))
	require.Equal(t, stored.ID+"\n"+first.pairNonce, request(mux, "GET", "/v1/identity", "").Body.String())
	require.Equal(t, 404, request(mux, "POST", "/v1/pair/"+stored.PIN, "protocol=1").Code)
	require.Equal(t, 401, request(mux, "POST", "/v1/wifi/pair", "protocol=1&pin=bogus").Code)
	pair := request(mux, "POST", "/v1/wifi/pair", "protocol=1&pin="+stored.PIN)
	require.Equal(t, 200, pair.Code)
	require.Equal(t, first.token+"\n"+stored.Secret, pair.Body.String())
	require.Equal(t, "catalog 1", request(mux, "GET", "/v1/session/"+first.token+"/poll", "").Body.String())

	second, mux := newWiFi(strings.Repeat("b", 32))
	wrong := fmt.Sprintf("protocol=1&proof=%s", pairingMAC(stored.Secret, "NXKit Wi-Fi client "+first.pairNonce))
	require.Equal(t, 401, request(mux, "POST", "/v1/wifi/pair", wrong).Code)
	for i := 0; i < 5; i++ {
		require.Equal(t, 401, request(mux, "POST", "/v1/wifi/pair", "protocol=1&pin=bogus").Code)
	}
	require.Equal(t, 429, request(mux, "POST", "/v1/wifi/pair", "protocol=1&pin="+stored.PIN).Code)
	proof := pairingMAC(stored.Secret, "NXKit Wi-Fi client "+second.pairNonce)
	pair = request(mux, "POST", "/v1/wifi/pair", "protocol=1&proof="+proof)
	require.Equal(t, 200, pair.Code)
	require.Equal(t, second.token+"\n"+pairingMAC(stored.Secret, "NXKit Wi-Fi server "+second.pairNonce+" "+second.token),
		pair.Body.String())
	require.NotContains(t, pair.Body.String(), stored.Secret)
}
