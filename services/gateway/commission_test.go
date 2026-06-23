package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func newCommissionServer(t *testing.T) (*GatewayServer, func()) {
	t.Helper()
	tempDir, err := os.MkdirTemp("", "omnihub_commission_test_*")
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
	// matterClient intentionally nil — exercises the authorize gate without a Matter backend.
	return &GatewayServer{db: db}, func() { db.Close(); mr.Close(); os.RemoveAll(tempDir) }
}

func commissionReq(scopesHdr, bodyJSON string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/api/devices/commission", strings.NewReader(bodyJSON))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-User-Id", "u-1")
	req.Header.Set("X-User-Scopes", scopesHdr) // Tyk wire format — build with tykScopes() (space-separated)
	return req
}

// TestCommission_ResidentSufficient verifies GAP D — commissioning is gated by
// omnihub:resident (not omnihub:critical). A resident-only token must pass the authorize
// gate; with matterClient nil it then returns 503 (Matter unavailable), proving the request
// got PAST authz. Before GAP D this returned 403 (critical required).
func TestCommission_ResidentSufficient(t *testing.T) {
	server, done := newCommissionServer(t)
	defer done()

	rec := httptest.NewRecorder()
	server.handleCommission(rec, commissionReq(tykScopes("omnihub:resident"), `{"pairing_code":"MT:ABC123"}`))
	got := rec.Result().StatusCode
	if got == http.StatusForbidden {
		t.Fatalf("resident must be sufficient for commission (GAP D), got 403")
	}
	if got != http.StatusServiceUnavailable {
		t.Errorf("expected 503 (matter nil → authz passed), got %d", got)
	}
}

// TestCommission_NonResidentForbidden verifies a token lacking omnihub:resident is 403.
func TestCommission_NonResidentForbidden(t *testing.T) {
	server, done := newCommissionServer(t)
	defer done()

	rec := httptest.NewRecorder()
	server.handleCommission(rec, commissionReq(tykScopes(), `{"pairing_code":"MT:ABC123"}`))
	if rec.Result().StatusCode != http.StatusForbidden {
		t.Errorf("expected 403 for missing resident scope, got %d", rec.Result().StatusCode)
	}
}

// TestCommission_WrongMethod verifies non-POST is 405.
func TestCommission_WrongMethod(t *testing.T) {
	server, done := newCommissionServer(t)
	defer done()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/devices/commission", nil)
	req.Header.Set("X-User-Id", "u-1")
	req.Header.Set("X-User-Scopes", tykScopes("omnihub:resident"))
	server.handleCommission(rec, req)
	if rec.Result().StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("expected 405, got %d", rec.Result().StatusCode)
	}
}
