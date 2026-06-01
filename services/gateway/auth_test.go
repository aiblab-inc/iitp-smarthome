package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestAuthSpace_Unauthorized verifies that missing Tyk identity headers 
// results in a strict 401 Unauthorized error before touching any DB/Redis logic.
func TestAuthSpace_Unauthorized(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "omnihub_auth_test_*")
	if err != nil {
		t.Fatalf("failed to create temp directory: %v", err)
	}
	defer os.RemoveAll(tempDir)

	GlobalConfig = &Config{
		DBPath:   filepath.Join(tempDir, "gateway_test.db"),
		MockAuth: false, // Turn off mock to test actual header parsing
	}

	db, err := InitDatabase()
	if err != nil {
		t.Fatalf("failed to init database: %v", err)
	}
	defer db.Close()

	server := &GatewayServer{db: db}

	// Simulated request WITHOUT any X-User-* identity headers
	req := httptest.NewRequest(http.MethodPost, "/api/spaces", strings.NewReader(`{"id":"space-01","name":"거실"}`))
	req.Header.Set("Content-Type", "application/json")
	
	rec := httptest.NewRecorder()
	server.handleSpaces(rec, req)

	res := rec.Result()
	defer res.Body.Close()

	if res.StatusCode != http.StatusUnauthorized {
		t.Errorf("expected status 401 Unauthorized for missing headers, got %d", res.StatusCode)
	}
	t.Log("Successfully verified: Missing Tyk headers strictly blocked with 401 Unauthorized.")
}

// TestAuthSpace_MemberForbidden verifies that a 'member' role is strictly 
// blocked with a 403 Forbidden error when attempting to perform admin CRUD actions.
func TestAuthSpace_MemberForbidden(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "omnihub_auth_test_*")
	if err != nil {
		t.Fatalf("failed to create temp directory: %v", err)
	}
	defer os.RemoveAll(tempDir)

	GlobalConfig = &Config{
		DBPath:   filepath.Join(tempDir, "gateway_test.db"),
		MockAuth: false,
	}

	db, err := InitDatabase()
	if err != nil {
		t.Fatalf("failed to init database: %v", err)
	}
	defer db.Close()

	server := &GatewayServer{db: db}

	// Simulated request with 'member' role (should be forbidden to POST/create space)
	req := httptest.NewRequest(http.MethodPost, "/api/spaces", strings.NewReader(`{"id":"space-01","name":"거실"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-User-Id", "user-uuid-member-01")
	req.Header.Set("X-User-Role", "member")
	
	rec := httptest.NewRecorder()
	server.handleSpaces(rec, req)

	res := rec.Result()
	defer res.Body.Close()

	if res.StatusCode != http.StatusForbidden {
		t.Errorf("expected status 403 Forbidden for member role space creation, got %d", res.StatusCode)
	}
	t.Log("Successfully verified: Member role blocked with 403 Forbidden when attempting CRUD action.")
}

// TestAuthSpace_SystemAdminPassesAuthorization verifies that a 'SYSTEM_ADMIN' role successfully 
// passes through the Tyk header security authorization middleware and reaches the execution loop.
// Note: Since Redis is offline during this test, it will eventually fail at the Redis HSET level and return a 500 error,
// but returning 500 (Redis mirror failed) instead of 403/401 proves that it successfully passed the authorization barrier!
func TestAuthSpace_SystemAdminPassesAuthorization(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "omnihub_auth_test_*")
	if err != nil {
		t.Fatalf("failed to create temp directory: %v", err)
	}
	defer os.RemoveAll(tempDir)

	GlobalConfig = &Config{
		DBPath:   filepath.Join(tempDir, "gateway_test.db"),
		MockAuth: false,
	}

	db, err := InitDatabase()
	if err != nil {
		t.Fatalf("failed to init database: %v", err)
	}
	defer db.Close()

	// Guarantee Redis is offline to trigger rollback
	GlobalRedis = &RedisService{client: nil}

	server := &GatewayServer{db: db}

	// Simulated request with 'SYSTEM_ADMIN' role
	req := httptest.NewRequest(http.MethodPost, "/api/spaces", strings.NewReader(`{"id":"space-kitchen","name":"주방"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-User-Id", "user-uuid-admin-01")
	req.Header.Set("X-User-Role", "SYSTEM_ADMIN")
	
	rec := httptest.NewRecorder()
	server.handleSpaces(rec, req)

	res := rec.Result()
	defer res.Body.Close()

	// Because of Redis offline, it must fail at HSET and return 500.
	// But 500 means it passed 401/403 security check and reached the SQLite/Redis database transaction layer!
	if res.StatusCode != http.StatusInternalServerError {
		t.Errorf("expected status 500 InternalServerError (due to Redis offline), but got %d", res.StatusCode)
	}
	t.Log("Successfully verified: SYSTEM_ADMIN role passed security clearance and reached DB/Redis transactional layer.")
}

// TestAuthSpace_MemberAllowsRead verifies that a 'member' role is allowed to perform 
// read operations (GET /api/spaces), yielding a successful response.
func TestAuthSpace_MemberAllowsRead(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "omnihub_auth_test_*")
	if err != nil {
		t.Fatalf("failed to create temp directory: %v", err)
	}
	defer os.RemoveAll(tempDir)

	GlobalConfig = &Config{
		DBPath:   filepath.Join(tempDir, "gateway_test.db"),
		MockAuth: false,
	}

	db, err := InitDatabase()
	if err != nil {
		t.Fatalf("failed to init database: %v", err)
	}
	defer db.Close()

	server := &GatewayServer{db: db}

	// Mock insert a space so GET returns actual data (done directly in SQL, bypassing Redis check)
	_, _ = db.Exec("INSERT INTO spaces (id, name) VALUES ('space-01', '거실')")

	// Simulated GET request with 'member' role
	req := httptest.NewRequest(http.MethodGet, "/api/spaces", nil)
	req.Header.Set("X-User-Id", "user-uuid-member-01")
	req.Header.Set("X-User-Role", "member")
	
	rec := httptest.NewRecorder()
	server.handleSpaces(rec, req)

	res := rec.Result()
	defer res.Body.Close()

	if res.StatusCode != http.StatusOK {
		t.Errorf("expected status 200 OK for member GET read request, got %d", res.StatusCode)
	}
	t.Log("Successfully verified: Member role successfully authorized to read spaces data.")
}

// TestTraceIdRelayPropagation verifies that the 'Distributed Trace ID Relay' mechanism (D9 / AGENTS.md) works:
// When Gateway receives X-Request-Id and X-Correlation-Id from Tyk/Client,
// it MUST successfully propagate (relay) these exact trace headers to downstream S2S HTTP requests (auth-core).
func TestTraceIdRelayPropagation(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "omnihub_trace_test_*")
	if err != nil {
		t.Fatalf("failed to create temp directory: %v", err)
	}
	defer os.RemoveAll(tempDir)

	expectedRequestID := "trace-req-id-abc-123"
	expectedCorrelationID := "trace-corr-id-xyz-987"
	targetUserID := "user-revoked-001"
	
	// 1. Start a local Mock HTTP Server representing auth-core to capture and verify propagated headers
	mockAuthCore := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Verify S2S auth header rules
		if r.Header.Get("X-Service-Key") == "" {
			t.Errorf("S2S verification error: missing master X-Service-Key header")
		}

		// Verify Distributed Trace Headers
		recReqID := r.Header.Get("X-Request-Id")
		recCorrID := r.Header.Get("X-Correlation-Id")

		if recReqID != expectedRequestID {
			t.Errorf("Trace relay failure: expected X-Request-Id '%s', got '%s'", expectedRequestID, recReqID)
		}
		if recCorrID != expectedCorrelationID {
			t.Errorf("Trace relay failure: expected X-Correlation-Id '%s', got '%s'", expectedCorrelationID, recCorrID)
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status": "ok"}`))
	}))
	defer mockAuthCore.Close()

	// 2. Inject mock environment configuration
	GlobalConfig = &Config{
		DBPath:   filepath.Join(tempDir, "gateway_test.db"),
		MockAuth: false,
	}

	db, err := InitDatabase()
	if err != nil {
		t.Fatalf("failed to init database: %v", err)
	}
	defer db.Close()

	// Overwrite environment variables for S2S target URL pointing to our local mock HTTP server
	os.Setenv("AUTH_SERVER_URL", mockAuthCore.URL)
	os.Setenv("OMNIHUB_MASTER_KEY", "test-secret-key")
	defer func() {
		os.Unsetenv("AUTH_SERVER_URL")
		os.Unsetenv("OMNIHUB_MASTER_KEY")
	}()

	server := &GatewayServer{db: db}

	// 3. Simulated Emergency Session Revocation Request WITH distributed trace headers injected by Tyk
	req := httptest.NewRequest(http.MethodPost, "/api/auth/revoke/"+targetUserID, nil)
	req.Header.Set("X-User-Id", "admin-system-admin-01")
	req.Header.Set("X-User-Role", "SYSTEM_ADMIN")
	
	// Inject Distributed Trace IDs
	req.Header.Set("X-Request-Id", expectedRequestID)
	req.Header.Set("X-Correlation-Id", expectedCorrelationID)

	rec := httptest.NewRecorder()
	server.handleAuthRevoke(rec, req)

	res := rec.Result()
	defer res.Body.Close()

	if res.StatusCode != http.StatusOK {
		t.Errorf("expected status 200 OK for S2S revoke call, got %d", res.StatusCode)
	}
	t.Log("Successfully verified: Distributed Trace IDs (Request-ID / Correlation-ID) successfully propagated to downstream S2S backchannels.")
}

