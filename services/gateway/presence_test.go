package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func newPresenceServer(t *testing.T) (*GatewayServer, func()) {
	t.Helper()
	tempDir, err := os.MkdirTemp("", "omnihub_presence_test_*")
	if err != nil {
		t.Fatalf("tempdir: %v", err)
	}
	GlobalConfig = &Config{DBPath: filepath.Join(tempDir, "gw.db"), MockAuth: false}
	db, err := InitDatabase()
	if err != nil {
		t.Fatalf("db: %v", err)
	}
	mr, err := miniredis.Run()
	if err != nil {
		t.Fatalf("miniredis: %v", err)
	}
	GlobalRedis = &RedisService{client: redis.NewClient(&redis.Options{Addr: mr.Addr()})}
	return &GatewayServer{db: db}, func() { db.Close(); mr.Close(); os.RemoveAll(tempDir) }
}

// registerReq builds a POST /api/presence/device/register request for the given user.
// presenceToken, when non-empty, is sent as X-Presence-Token (in-place upsert path).
func registerReq(userID, bodyJSON, presenceToken string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/api/presence/device/register", strings.NewReader(bodyJSON))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-User-Id", userID)
	req.Header.Set("X-User-Scopes", tykScopes("omnihub:resident"))
	if presenceToken != "" {
		req.Header.Set("X-Presence-Token", presenceToken)
	}
	return req
}

type presenceDeviceRow struct {
	TokenHash  string
	UserID     string
	DeviceID   string
	HomeBssids string
}

func presenceRows(t *testing.T, s *GatewayServer) []presenceDeviceRow {
	t.Helper()
	rows, err := s.db.QueryContext(context.Background(),
		"SELECT token_hash, user_id, device_id, home_bssids FROM presence_devices ORDER BY created_at")
	if err != nil {
		t.Fatalf("query presence_devices: %v", err)
	}
	defer rows.Close()
	var out []presenceDeviceRow
	for rows.Next() {
		var r presenceDeviceRow
		if err := rows.Scan(&r.TokenHash, &r.UserID, &r.DeviceID, &r.HomeBssids); err != nil {
			t.Fatalf("scan: %v", err)
		}
		out = append(out, r)
	}
	return out
}

// doRegister runs the handler and returns the issued presence_token (expects 200).
func doRegister(t *testing.T, s *GatewayServer, userID, bodyJSON, presenceToken string) string {
	t.Helper()
	rec := httptest.NewRecorder()
	s.handlePresenceDeviceRegister(rec, registerReq(userID, bodyJSON, presenceToken))
	if rec.Result().StatusCode != http.StatusOK {
		t.Fatalf("register %s: expected 200, got %d", bodyJSON, rec.Result().StatusCode)
	}
	var resp struct {
		PresenceToken string `json:"presence_token"`
	}
	if err := json.NewDecoder(rec.Result().Body).Decode(&resp); err != nil {
		t.Fatalf("decode resp: %v", err)
	}
	return resp.PresenceToken
}

// TestPresence_RegisterStoresHomeBssids verifies the GAP C body {device_id, home_bssids}
// is persisted (home_bssids as a JSON array string).
func TestPresence_RegisterStoresHomeBssids(t *testing.T) {
	server, done := newPresenceServer(t)
	defer done()

	token := doRegister(t, server, "u-1", `{"device_id":"mom-phone","home_bssids":["aa:bb:cc:dd:ee:ff","11:22:33:44:55:66"]}`, "")
	if token == "" {
		t.Fatal("expected a presence_token")
	}
	rows := presenceRows(t, server)
	if len(rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(rows))
	}
	if rows[0].DeviceID != "mom-phone" {
		t.Errorf("device_id mismatch: %q", rows[0].DeviceID)
	}
	var bssids []string
	if err := json.Unmarshal([]byte(rows[0].HomeBssids), &bssids); err != nil {
		t.Fatalf("home_bssids not valid JSON array: %q (%v)", rows[0].HomeBssids, err)
	}
	if len(bssids) != 2 || bssids[0] != "aa:bb:cc:dd:ee:ff" {
		t.Errorf("home_bssids not stored: %+v", bssids)
	}
}

// TestPresence_ReregisterWithTokenInPlace verifies that re-registering with an existing
// X-Presence-Token (same owner) updates home_bssids in place WITHOUT reissuing the token
// or adding a row (정본 §187 집합 조립 A).
func TestPresence_ReregisterWithTokenInPlace(t *testing.T) {
	server, done := newPresenceServer(t)
	defer done()

	token := doRegister(t, server, "u-1", `{"device_id":"mom-phone","home_bssids":["aa:bb:cc:dd:ee:ff"]}`, "")

	// Re-register with the existing token + an expanded BSSID set.
	got := doRegister(t, server, "u-1", `{"device_id":"mom-phone","home_bssids":["aa:bb:cc:dd:ee:ff","99:99:99:99:99:99"]}`, token)
	if got != token {
		t.Errorf("expected same token returned (no reissue), got %q want %q", got, token)
	}
	rows := presenceRows(t, server)
	if len(rows) != 1 {
		t.Fatalf("in-place upsert must not add a row, got %d", len(rows))
	}
	var bssids []string
	json.Unmarshal([]byte(rows[0].HomeBssids), &bssids)
	if len(bssids) != 2 || bssids[1] != "99:99:99:99:99:99" {
		t.Errorf("home_bssids not updated in place: %+v", bssids)
	}
}

// TestPresence_ReregisterWithoutTokenNewRow verifies that registering again WITHOUT a token
// mints a new token and a new row (정본: 미동봉/재설치/분실 → 신규).
func TestPresence_ReregisterWithoutTokenNewRow(t *testing.T) {
	server, done := newPresenceServer(t)
	defer done()

	t1 := doRegister(t, server, "u-1", `{"device_id":"mom-phone","home_bssids":["aa:bb:cc:dd:ee:ff"]}`, "")
	t2 := doRegister(t, server, "u-1", `{"device_id":"mom-phone","home_bssids":["aa:bb:cc:dd:ee:ff"]}`, "")
	if t1 == t2 {
		t.Fatal("expected distinct tokens for token-less re-register")
	}
	if rows := presenceRows(t, server); len(rows) != 2 {
		t.Fatalf("expected 2 rows, got %d", len(rows))
	}
}

// TestPresence_ForeignTokenMintsNew verifies that an X-Presence-Token belonging to a
// DIFFERENT user does not update the other user's row — it mints a fresh row for the caller.
func TestPresence_ForeignTokenMintsNew(t *testing.T) {
	server, done := newPresenceServer(t)
	defer done()

	otherToken := doRegister(t, server, "u-other", `{"device_id":"dad-phone","home_bssids":["00:00:00:00:00:00"]}`, "")

	// u-1 presents u-other's token — must NOT touch u-other's row.
	mine := doRegister(t, server, "u-1", `{"device_id":"mom-phone","home_bssids":["aa:aa:aa:aa:aa:aa"]}`, otherToken)
	if mine == otherToken {
		t.Fatal("must not reissue another user's token")
	}
	rows := presenceRows(t, server)
	if len(rows) != 2 {
		t.Fatalf("expected 2 distinct rows, got %d", len(rows))
	}
	for _, r := range rows {
		if r.UserID == "u-other" {
			var bssids []string
			json.Unmarshal([]byte(r.HomeBssids), &bssids)
			if len(bssids) != 1 || bssids[0] != "00:00:00:00:00:00" {
				t.Errorf("foreign user's row was mutated: %+v", bssids)
			}
		}
	}
}

// TestPresence_RegisterMissingDeviceID verifies device_id is required (400).
func TestPresence_RegisterMissingDeviceID(t *testing.T) {
	server, done := newPresenceServer(t)
	defer done()
	rec := httptest.NewRecorder()
	server.handlePresenceDeviceRegister(rec, registerReq("u-1", `{"home_bssids":["aa:bb:cc:dd:ee:ff"]}`, ""))
	if rec.Result().StatusCode != http.StatusBadRequest {
		t.Errorf("expected 400 for missing device_id, got %d", rec.Result().StatusCode)
	}
}

// TestPresence_RegisterWrongMethod verifies non-POST is 405.
func TestPresence_RegisterWrongMethod(t *testing.T) {
	server, done := newPresenceServer(t)
	defer done()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/presence/device/register", nil)
	req.Header.Set("X-User-Id", "u-1")
	req.Header.Set("X-User-Scopes", tykScopes("omnihub:resident"))
	server.handlePresenceDeviceRegister(rec, req)
	if rec.Result().StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("expected 405, got %d", rec.Result().StatusCode)
	}
}
