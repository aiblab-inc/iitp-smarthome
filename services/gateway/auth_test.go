package main

import (
	"context"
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
		MockAuth: false,
	}

	db, err := InitDatabase()
	if err != nil {
		t.Fatalf("failed to init database: %v", err)
	}
	defer db.Close()

	server := &GatewayServer{db: db}

	req := httptest.NewRequest(http.MethodPost, "/api/spaces", strings.NewReader(`{"id":"space-01","name":"거실"}`))
	req.Header.Set("Content-Type", "application/json")

	rec := httptest.NewRecorder()
	server.handleSpaces(rec, req)

	res := rec.Result()
	defer res.Body.Close()

	if res.StatusCode != http.StatusUnauthorized {
		t.Errorf("expected status 401 Unauthorized for missing headers, got %d", res.StatusCode)
	}
}

// TestAuthSpace_NonResidentForbidden verifies that a user who is authenticated
// but not in omnihub-residents group (L1) is blocked with 403.
func TestAuthSpace_NonResidentForbidden(t *testing.T) {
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

	// Valid user but not in omnihub-residents group → L1 fails
	req := httptest.NewRequest(http.MethodPost, "/api/spaces", strings.NewReader(`{"id":"space-01","name":"거실"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-User-Id", "user-uuid-outsider-01")
	req.Header.Set("X-User-Role", "USER")
	// X-User-Groups intentionally omitted

	rec := httptest.NewRecorder()
	server.handleSpaces(rec, req)

	res := rec.Result()
	defer res.Body.Close()

	if res.StatusCode != http.StatusForbidden {
		t.Errorf("expected status 403 Forbidden for non-resident, got %d", res.StatusCode)
	}
}

// TestAuthSpace_ResidentPassesAuthorization verifies that a resident
// (omnihub-residents group + omnihub:owner scope) passes L1+L2 and reaches the DB layer.
// Redis is offline → expects 500 (proves auth passed, not 401/403).
func TestAuthSpace_ResidentPassesAuthorization(t *testing.T) {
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

	GlobalRedis = &RedisService{client: nil}

	server := &GatewayServer{db: db}

	req := httptest.NewRequest(http.MethodPost, "/api/spaces", strings.NewReader(`{"id":"space-kitchen","name":"주방"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-User-Id", "user-uuid-resident-01")
	req.Header.Set("X-User-Role", "USER")
	req.Header.Set("X-User-Groups", `["omnihub-residents"]`)
	req.Header.Set("X-User-Scopes", `["omnihub:owner"]`)

	rec := httptest.NewRecorder()
	server.handleSpaces(rec, req)

	res := rec.Result()
	defer res.Body.Close()

	// 500 = passed auth, failed at Redis mirror layer
	if res.StatusCode != http.StatusInternalServerError {
		t.Errorf("expected status 500 (Redis offline, auth passed), got %d", res.StatusCode)
	}
}

// TestAuthSpace_ResidentAllowsRead verifies that a resident can perform GET reads.
func TestAuthSpace_ResidentAllowsRead(t *testing.T) {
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

	_, _ = db.Exec("INSERT INTO spaces (id, name) VALUES ('space-01', '거실')")

	req := httptest.NewRequest(http.MethodGet, "/api/spaces", nil)
	req.Header.Set("X-User-Id", "user-uuid-resident-01")
	req.Header.Set("X-User-Role", "USER")
	req.Header.Set("X-User-Groups", `["omnihub-residents"]`)
	req.Header.Set("X-User-Scopes", `["omnihub:owner"]`)

	rec := httptest.NewRecorder()
	server.handleSpaces(rec, req)

	res := rec.Result()
	defer res.Body.Close()

	if res.StatusCode != http.StatusOK {
		t.Errorf("expected status 200 OK for resident GET read request, got %d", res.StatusCode)
	}
}

// TestTraceIdRelayPropagation verifies that the Gateway propagates distributed trace headers
// (X-Request-Id, X-Correlation-Id) to downstream S2S calls via OAuth2 Bearer auth.
// handleAuthRevoke requires omnihub:admin:critical scope (L3 elevation).
func TestTraceIdRelayPropagation(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "omnihub_trace_test_*")
	if err != nil {
		t.Fatalf("failed to create temp directory: %v", err)
	}
	defer os.RemoveAll(tempDir)

	expectedRequestID := "trace-req-id-abc-123"
	expectedCorrelationID := "trace-corr-id-xyz-987"
	targetUserID := "user-revoked-001"
	mockBearerToken := "mock-s2s-bearer-token"

	// Mock auth-core: handles token issuance and revoke endpoint
	mockAuthCore := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/auth/token":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"access_token":"` + mockBearerToken + `","expires_in":3600}`))

		case strings.HasSuffix(r.URL.Path, "/api/auth/internal/token/revoke"):
			// Verify OAuth2 Bearer (not X-Service-Key)
			authHeader := r.Header.Get("Authorization")
			if authHeader != "Bearer "+mockBearerToken {
				t.Errorf("S2S auth error: expected 'Bearer %s', got '%s'", mockBearerToken, authHeader)
			}
			// Verify distributed trace header relay
			if got := r.Header.Get("X-Request-Id"); got != expectedRequestID {
				t.Errorf("trace relay: expected X-Request-Id '%s', got '%s'", expectedRequestID, got)
			}
			if got := r.Header.Get("X-Correlation-Id"); got != expectedCorrelationID {
				t.Errorf("trace relay: expected X-Correlation-Id '%s', got '%s'", expectedCorrelationID, got)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))

		default:
			http.NotFound(w, r)
		}
	}))
	defer mockAuthCore.Close()

	GlobalConfig = &Config{
		DBPath:   filepath.Join(tempDir, "gateway_test.db"),
		MockAuth: false,
	}

	db, err := InitDatabase()
	if err != nil {
		t.Fatalf("failed to init database: %v", err)
	}
	defer db.Close()

	server := &GatewayServer{
		db:        db,
		s2sClient: NewAuthS2SClient(mockAuthCore.URL, "test-client", "test-secret"),
	}

	req := httptest.NewRequest(http.MethodPost, "/api/auth/revoke/"+targetUserID, nil)
	req.Header.Set("X-User-Id", "admin-resident-01")
	req.Header.Set("X-User-Role", "USER")
	req.Header.Set("X-User-Groups", `["omnihub-residents"]`)
	req.Header.Set("X-User-Scopes", `["omnihub:owner","omnihub:admin:critical"]`) // L3: elevation scope
	req.Header.Set("X-Request-Id", expectedRequestID)
	req.Header.Set("X-Correlation-Id", expectedCorrelationID)

	// Inject trace IDs into request context (simulating what loggingMiddleware provides)
	ctx := context.WithValue(req.Context(), "x-request-id", expectedRequestID)
	ctx = context.WithValue(ctx, "x-correlation-id", expectedCorrelationID)
	req = req.WithContext(ctx)

	rec := httptest.NewRecorder()
	server.handleAuthRevoke(rec, req)

	res := rec.Result()
	defer res.Body.Close()

	if res.StatusCode != http.StatusOK {
		t.Errorf("expected 200 OK for S2S revoke with trace relay, got %d", res.StatusCode)
	}
}
