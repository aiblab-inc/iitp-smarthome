package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

// setupStatusAuthServer serves aib-auth's keyless GET /setup/status with a fixed flag.
func setupStatusAuthServer(t *testing.T, bootstrapped bool) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/setup/status" {
			w.Header().Set("Content-Type", "application/json")
			if bootstrapped {
				_, _ = w.Write([]byte(`{"bootstrapped":true}`))
			} else {
				_, _ = w.Write([]byte(`{"bootstrapped":false}`))
			}
			return
		}
		http.NotFound(w, r)
	}))
}

func newSetupStatusServer(t *testing.T, authURL string) (*GatewayServer, func()) {
	t.Helper()
	tempDir, err := os.MkdirTemp("", "omnihub_setup_test_*")
	if err != nil {
		t.Fatalf("tempdir: %v", err)
	}
	GlobalConfig = &Config{DBPath: filepath.Join(tempDir, "gw.db"), MockAuth: false}
	GlobalRedis = &RedisService{client: nil} // 결정론: core health = unknown(best-effort, nil-safe)
	db, err := InitDatabase()
	if err != nil {
		t.Fatalf("db: %v", err)
	}
	server := &GatewayServer{db: db, s2sClient: NewAuthS2SClient(authURL, "gw", "secret")}
	return server, func() { db.Close(); os.RemoveAll(tempDir) }
}

func getSetupStatus(t *testing.T, server *GatewayServer) (int, map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	server.handleSetupStatus(rec, httptest.NewRequest(http.MethodGet, "/api/setup/status", nil))
	res := rec.Result()
	defer res.Body.Close()
	var body map[string]any
	_ = json.NewDecoder(res.Body).Decode(&body)
	return res.StatusCode, body
}

func missingSet(body map[string]any) map[string]bool {
	out := map[string]bool{}
	if arr, ok := body["missing"].([]any); ok {
		for _, v := range arr {
			if s, ok := v.(string); ok {
				out[s] = true
			}
		}
	}
	return out
}

// TestSetupStatus_AllMissing: not bootstrapped, no household, no spaces → all three missing.
// (2-(B): the default-space seed is removed, so a fresh DB starts with zero spaces.)
func TestSetupStatus_AllMissing(t *testing.T) {
	auth := setupStatusAuthServer(t, false)
	defer auth.Close()
	server, done := newSetupStatusServer(t, auth.URL)
	defer done()

	code, body := getSetupStatus(t, server)
	if code != http.StatusOK {
		t.Fatalf("got %d", code)
	}
	if body["configured"] != false {
		t.Errorf("expected configured=false")
	}
	m := missingSet(body)
	if !m["admin"] || !m["address"] || !m["spaces"] {
		t.Errorf("expected all three missing, got %v", body["missing"])
	}
}

// TestSetupStatus_Configured: bootstrapped + address + spaces>0 → configured, missing=[].
func TestSetupStatus_Configured(t *testing.T) {
	auth := setupStatusAuthServer(t, true)
	defer auth.Close()
	server, done := newSetupStatusServer(t, auth.URL)
	defer done()
	if _, err := server.db.Exec("INSERT INTO household (k,v) VALUES ('address','서울시')"); err != nil {
		t.Fatalf("seed household: %v", err)
	}
	if _, err := server.db.Exec("INSERT INTO spaces (id,name) VALUES ('s1','거실')"); err != nil {
		t.Fatalf("seed spaces: %v", err)
	}

	code, body := getSetupStatus(t, server)
	if code != http.StatusOK {
		t.Fatalf("got %d", code)
	}
	if body["configured"] != true {
		t.Errorf("expected configured=true, missing=%v", body["missing"])
	}
}

// TestSetupStatus_PartialAddressMissing: bootstrapped + spaces, no address → missing=[address].
func TestSetupStatus_PartialAddressMissing(t *testing.T) {
	auth := setupStatusAuthServer(t, true)
	defer auth.Close()
	server, done := newSetupStatusServer(t, auth.URL)
	defer done()
	if _, err := server.db.Exec("INSERT INTO spaces (id,name) VALUES ('s1','거실')"); err != nil {
		t.Fatalf("seed spaces: %v", err)
	}

	code, body := getSetupStatus(t, server)
	if code != http.StatusOK {
		t.Fatalf("got %d", code)
	}
	if body["configured"] != false {
		t.Errorf("expected configured=false")
	}
	m := missingSet(body)
	if len(m) != 1 || !m["address"] {
		t.Errorf("expected missing=[address], got %v", body["missing"])
	}
}

// TestSetupStatus_AuthDownReturns503: aib-auth unreachable → cannot determine → 503.
func TestSetupStatus_AuthDownReturns503(t *testing.T) {
	server, done := newSetupStatusServer(t, "http://127.0.0.1:1") // refused
	defer done()
	code, _ := getSetupStatus(t, server)
	if code != http.StatusServiceUnavailable {
		t.Errorf("expected 503 when auth unreachable, got %d", code)
	}
}

// TestSetupStatus_IncludesCoreHealth verifies the non-gating core health summary: configured
// reflects ONLY onboarding (stays true with address+spaces) while core.overall reports the
// runtime liveness independently (down here — no service heartbeats seeded), gateway=self-alive.
func TestSetupStatus_IncludesCoreHealth(t *testing.T) {
	auth := setupStatusAuthServer(t, true)
	defer auth.Close()
	server, done := newSetupStatusServer(t, auth.URL)
	defer done()
	if _, err := server.db.Exec("INSERT INTO household (k,v) VALUES ('address','서울시')"); err != nil {
		t.Fatalf("seed household: %v", err)
	}
	if _, err := server.db.Exec("INSERT INTO spaces (id,name) VALUES ('s1','거실')"); err != nil {
		t.Fatalf("seed spaces: %v", err)
	}
	mr, err := miniredis.Run()
	if err != nil {
		t.Fatalf("miniredis: %v", err)
	}
	defer mr.Close()
	prev := GlobalRedis
	GlobalRedis = &RedisService{client: redis.NewClient(&redis.Options{Addr: mr.Addr()})}
	defer func() { GlobalRedis = prev }()

	code, body := getSetupStatus(t, server)
	if code != http.StatusOK {
		t.Fatalf("got %d", code)
	}
	// onboarding done → configured=true regardless of core health (non-gating).
	if body["configured"] != true {
		t.Errorf("configured must stay true (onboarding done) even when core is down, missing=%v", body["missing"])
	}
	core, ok := body["core"].(map[string]any)
	if !ok {
		t.Fatalf("core field missing/malformed: %v", body["core"])
	}
	// keyless path: coarse overall only (no required core heartbeats → down).
	if core["overall"] != "down" {
		t.Errorf("expected core.overall=down (no service heartbeats), got %v", core["overall"])
	}
	// SECURITY: keyless setup/status must NOT enumerate per-service/extension names/states.
	if _, leaked := core["services"]; leaked {
		t.Errorf("keyless setup/status leaked per-service enumeration: %v", core)
	}
}

// TestSetupStatus_MockAuthSkipsBootstrapCheck: in MockAuth dev, admin is assumed bootstrapped
// (no real aib-auth) so only local signals (address/spaces) gate.
func TestSetupStatus_MockAuthSkipsBootstrapCheck(t *testing.T) {
	server, done := newSetupStatusServer(t, "http://auth.invalid")
	defer done()
	GlobalConfig.MockAuth = true
	if _, err := server.db.Exec("INSERT INTO household (k,v) VALUES ('address','서울시')"); err != nil {
		t.Fatalf("seed household: %v", err)
	}
	if _, err := server.db.Exec("INSERT INTO spaces (id,name) VALUES ('s1','거실')"); err != nil {
		t.Fatalf("seed spaces: %v", err)
	}

	code, body := getSetupStatus(t, server)
	if code != http.StatusOK {
		t.Fatalf("got %d (MockAuth must not call aib-auth)", code)
	}
	if body["configured"] != true {
		t.Errorf("expected configured=true in MockAuth with address+spaces, missing=%v", body["missing"])
	}
}
