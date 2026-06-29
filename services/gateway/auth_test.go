package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/shared-go/auth_s2s"
	"github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/shared-go/logger"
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
		DBPath: filepath.Join(tempDir, "gateway_test.db"),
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

// TestAuthSpace_NonResidentForbidden verifies that an authenticated user lacking
// the omnihub:resident scope is blocked with 403 (모델 A — scope 단일근거, 그룹 게이팅 없음).
func TestAuthSpace_NonResidentForbidden(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "omnihub_auth_test_*")
	if err != nil {
		t.Fatalf("failed to create temp directory: %v", err)
	}
	defer os.RemoveAll(tempDir)

	GlobalConfig = &Config{
		DBPath: filepath.Join(tempDir, "gateway_test.db"),
	}

	db, err := InitDatabase()
	if err != nil {
		t.Fatalf("failed to init database: %v", err)
	}
	defer db.Close()

	server := &GatewayServer{db: db}

	// Valid identity but no omnihub:resident scope → authorize fails (insufficient scope)
	req := httptest.NewRequest(http.MethodPost, "/api/spaces", strings.NewReader(`{"id":"space-01","name":"거실"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-User-Id", "user-uuid-outsider-01")
	// X-User-Scopes intentionally omitted

	rec := httptest.NewRecorder()
	server.handleSpaces(rec, req)

	res := rec.Result()
	defer res.Body.Close()

	if res.StatusCode != http.StatusForbidden {
		t.Errorf("expected status 403 Forbidden for non-resident, got %d", res.StatusCode)
	}
}

// TestAuthSpace_ResidentPassesAuthorization verifies that a user holding the
// omnihub:resident scope passes authorization and reaches the DB layer.
// Redis is offline → expects 500 (proves auth passed, not 401/403).
func TestAuthSpace_ResidentPassesAuthorization(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "omnihub_auth_test_*")
	if err != nil {
		t.Fatalf("failed to create temp directory: %v", err)
	}
	defer os.RemoveAll(tempDir)

	GlobalConfig = &Config{
		DBPath: filepath.Join(tempDir, "gateway_test.db"),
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
	req.Header.Set("X-User-Groups", tykGroups("omnihub-residents"))
	req.Header.Set("X-User-Scopes", tykScopes("omnihub:resident"))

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
		DBPath: filepath.Join(tempDir, "gateway_test.db"),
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
	req.Header.Set("X-User-Groups", tykGroups("omnihub-residents"))
	req.Header.Set("X-User-Scopes", tykScopes("omnihub:resident"))

	rec := httptest.NewRecorder()
	server.handleSpaces(rec, req)

	res := rec.Result()
	defer res.Body.Close()

	if res.StatusCode != http.StatusOK {
		t.Errorf("expected status 200 OK for resident GET read request, got %d", res.StatusCode)
	}
}

// TestAuthSpace_ResidentDeniedOnCritical verifies model A 2계층: a user with only
// omnihub:resident is denied (403) on a critical route (DELETE space requires omnihub:critical).
func TestAuthSpace_ResidentDeniedOnCritical(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "omnihub_auth_test_*")
	if err != nil {
		t.Fatalf("failed to create temp directory: %v", err)
	}
	defer os.RemoveAll(tempDir)

	GlobalConfig = &Config{
		DBPath: filepath.Join(tempDir, "gateway_test.db"),
	}

	db, err := InitDatabase()
	if err != nil {
		t.Fatalf("failed to init database: %v", err)
	}
	defer db.Close()

	server := &GatewayServer{db: db}

	// resident scope만 보유 — critical 라우트(공간 삭제)는 거부되어야 함
	req := httptest.NewRequest(http.MethodDelete, "/api/spaces/space-01", nil)
	req.Header.Set("X-User-Id", "user-uuid-resident-01")
	req.Header.Set("X-User-Scopes", tykScopes("omnihub:resident"))

	rec := httptest.NewRecorder()
	server.handleSpaces(rec, req)

	res := rec.Result()
	defer res.Body.Close()

	if res.StatusCode != http.StatusForbidden {
		t.Errorf("expected status 403 Forbidden for resident on critical route, got %d", res.StatusCode)
	}
}

// TestAuthWallpad_BaselineMapsToResident verifies the 월패드 baseline 신원-매핑 (auth.md §2.1,
// D26 #2): a SERVICE token whose client_id matches WALLPAD_S2S_CLIENT_ID is mapped to an
// omnihub:resident device session (scopes synthesized, user=null) and passes resident reads.
func TestAuthWallpad_BaselineMapsToResident(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "omnihub_auth_test_*")
	if err != nil {
		t.Fatalf("failed to create temp directory: %v", err)
	}
	defer os.RemoveAll(tempDir)

	GlobalConfig = &Config{
		DBPath:             filepath.Join(tempDir, "gateway_test.db"),
		WallpadS2SClientID: "wallpad-s2s",
	}

	db, err := InitDatabase()
	if err != nil {
		t.Fatalf("failed to init database: %v", err)
	}
	defer db.Close()

	server := &GatewayServer{db: db}
	_, _ = db.Exec("INSERT INTO spaces (id, name) VALUES ('space-01', '거실')")

	// 월패드 client 토큰: role=SERVICE(단수), client_id=wallpad-s2s, scope 헤더 없음.
	req := httptest.NewRequest(http.MethodGet, "/api/spaces", nil)
	req.Header.Set("X-User-Role", "SERVICE")
	req.Header.Set("X-Client-Id", "wallpad-s2s")

	rec := httptest.NewRecorder()
	server.handleSpaces(rec, req)

	res := rec.Result()
	defer res.Body.Close()

	if res.StatusCode != http.StatusOK {
		t.Errorf("expected 200 OK for wallpad baseline (resident mapping), got %d", res.StatusCode)
	}
}

// TestAuthWallpad_NonWallpadServiceRejected verifies fail-closed: a SERVICE token from any
// client other than the wallpad has no public-path identity and is rejected (401).
func TestAuthWallpad_NonWallpadServiceRejected(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "omnihub_auth_test_*")
	if err != nil {
		t.Fatalf("failed to create temp directory: %v", err)
	}
	defer os.RemoveAll(tempDir)

	GlobalConfig = &Config{
		DBPath:             filepath.Join(tempDir, "gateway_test.db"),
		WallpadS2SClientID: "wallpad-s2s",
	}

	db, err := InitDatabase()
	if err != nil {
		t.Fatalf("failed to init database: %v", err)
	}
	defer db.Close()

	server := &GatewayServer{db: db}

	req := httptest.NewRequest(http.MethodGet, "/api/spaces", nil)
	req.Header.Set("X-User-Role", "SERVICE")
	req.Header.Set("X-Client-Id", "gateway-s2s") // 비-월패드 service 클라이언트

	rec := httptest.NewRecorder()
	server.handleSpaces(rec, req)

	res := rec.Result()
	defer res.Body.Close()

	if res.StatusCode != http.StatusUnauthorized {
		t.Errorf("expected 401 for non-wallpad SERVICE token, got %d", res.StatusCode)
	}
}

// TestAuthWallpad_DeniedOnCritical verifies the 공용 월패드 구조적 제외 불변식 (§9): the wallpad
// baseline maps to omnihub:resident ONLY, so a critical route (DELETE space) is denied (403).
func TestAuthWallpad_DeniedOnCritical(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "omnihub_auth_test_*")
	if err != nil {
		t.Fatalf("failed to create temp directory: %v", err)
	}
	defer os.RemoveAll(tempDir)

	GlobalConfig = &Config{
		DBPath:             filepath.Join(tempDir, "gateway_test.db"),
		WallpadS2SClientID: "wallpad-s2s",
	}

	db, err := InitDatabase()
	if err != nil {
		t.Fatalf("failed to init database: %v", err)
	}
	defer db.Close()

	server := &GatewayServer{db: db}

	req := httptest.NewRequest(http.MethodDelete, "/api/spaces/space-01", nil)
	req.Header.Set("X-User-Role", "SERVICE")
	req.Header.Set("X-Client-Id", "wallpad-s2s")

	rec := httptest.NewRecorder()
	server.handleSpaces(rec, req)

	res := rec.Result()
	defer res.Body.Close()

	if res.StatusCode != http.StatusForbidden {
		t.Errorf("expected 403 for wallpad on critical route, got %d", res.StatusCode)
	}
}

// TestProjectMessengerRouting verifies the N1 non-sensitive messenger_routing projection.
func TestProjectMessengerRouting(t *testing.T) {
	// 계정은 평탄 스칼라 키 account_telegram·account_discord 로 저장되고, 투영이 nested accounts
	// {telegram,discord} 로 조립한다(messenger 소비 형태). provider 키는 routing.py lookup 과 일치해야 한다.
	cases := []struct {
		name     string
		in       string
		wantSubs []string // 모두 포함되어야 할 부분문자열 (nil/빈 = 빈 투영 기대)
	}{
		{"both+quiet", `{"account_telegram":"tg-1","account_discord":"dc-1","quiet_start":"22:00","quiet_end":"07:00","secret":"x"}`, []string{`"accounts"`, `"telegram":"tg-1"`, `"discord":"dc-1"`, `"quiet_start"`}},
		{"telegram only", `{"account_telegram":"tg-1"}`, []string{`"telegram":"tg-1"`}},
		{"quiet only (no accounts)", `{"quiet_start":"22:00","quiet_end":"07:00"}`, []string{`"quiet_start"`}},
		{"no messenger info", `{"display_name":"홍길동"}`, nil},
		{"empty-string accounts", `{"account_telegram":"","account_discord":""}`, nil},
		{"null", `null`, nil},
		{"empty", ``, nil},
	}
	for _, c := range cases {
		got := projectMessengerRouting([]byte(c.in))
		if len(c.wantSubs) == 0 {
			if got != "" {
				t.Errorf("%s: expected empty projection, got %q", c.name, got)
			}
			continue
		}
		for _, sub := range c.wantSubs {
			if !strings.Contains(got, sub) {
				t.Errorf("%s: expected projection to contain %q, got %q", c.name, sub, got)
			}
		}
		// 민감정보(secret)·평탄 원본키(account_*)는 투영되지 않아야 한다(소비 형태 = nested accounts 만)
		if strings.Contains(got, "secret") || strings.Contains(got, "account_telegram") {
			t.Errorf("%s: projection leaked source/sensitive field: %q", c.name, got)
		}
	}
}

// TestTraceIdRelayPropagation verifies that the Go S2S SDK propagates distributed trace
// headers (X-Request-Id, X-Correlation-Id) and the OAuth2 Bearer token to auth-server on
// the v0.8.0 backchannel paths (/auth/token, /internal/users/{id}/profile).
func TestTraceIdRelayPropagation(t *testing.T) {
	expectedRequestID := "trace-req-id-abc-123"
	expectedCorrelationID := "trace-corr-id-xyz-987"
	targetUserID := "user-001"
	mockBearerToken := "mock-s2s-bearer-token"

	// Mock auth-server: token issuance + single-profile backchannel
	mockAuthServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/auth/token":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"access_token":"` + mockBearerToken + `","expires_in":3600}`))

		case "/internal/users/" + targetUserID + "/profile":
			// Verify OAuth2 Bearer (not X-Service-Key)
			if authHeader := r.Header.Get("Authorization"); authHeader != "Bearer "+mockBearerToken {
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
			_, _ = w.Write([]byte(`{"id":"` + targetUserID + `","email":"u@example.com","name":"테스터"}`))

		default:
			http.NotFound(w, r)
		}
	}))
	defer mockAuthServer.Close()

	client := auth_s2s.NewClient(mockAuthServer.URL, "test-client", "test-secret")

	// Inject trace IDs into context via the canonical logger.TraceContext
	// (simulating what loggingMiddleware provides; the S2S client relays from here)
	ctx := logger.ContextWithTrace(context.Background(), expectedRequestID, expectedCorrelationID)

	profile, err := client.GetUserProfile(ctx, targetUserID)
	if err != nil {
		t.Fatalf("expected successful S2S profile fetch with trace relay, got error: %v", err)
	}
	if profile.ID != targetUserID {
		t.Errorf("expected profile id '%s', got '%s'", targetUserID, profile.ID)
	}
}
