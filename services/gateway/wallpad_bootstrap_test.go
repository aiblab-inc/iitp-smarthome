package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// newBootstrapServer builds a GatewayServer whose s2sClient points at the mock auth-server and
// seeds GlobalConfig with the broker's env-derived fields. Mirrors newChatAuthServer's inline
// construction (no shared newTestServer helper exists in this package).
func newBootstrapServer(t *testing.T, authURL string) *GatewayServer {
	t.Helper()
	GlobalConfig = &Config{
		WallpadS2SClientID:          "wallpad-s2s",
		WallpadS2SSecret:            "secret",
		WallpadBootstrapTrustedCIDR: "10.0.0.0/8",
	}
	// s2sClient.authServerURL (정본 base) 가 client_credentials 대행의 타깃 — 실 배선과 동형.
	return &GatewayServer{s2sClient: NewAuthS2SClient(authURL, "gateway-s2s", "secret")}
}

// TestBootstrapToken_TrustedNetworkReturnsToken verifies a caller inside the trusted CIDR gets a
// 200 with only {access_token,expires_in} echoed from the auth-server client_credentials exchange.
func TestBootstrapToken_TrustedNetworkReturnsToken(t *testing.T) {
	auth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/auth/token" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"wallpad-jwt","token_type":"Bearer","expires_in":3600}`))
	}))
	defer auth.Close()
	s := newBootstrapServer(t, auth.URL)

	req := httptest.NewRequest(http.MethodGet, "/api/wallpad/bootstrap-token", nil)
	req.Header.Set("X-Forwarded-For", "10.1.2.3")
	w := httptest.NewRecorder()
	s.handleWallpadBootstrapToken(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	var body map[string]any
	if err := json.NewDecoder(w.Result().Body).Decode(&body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body["access_token"] != "wallpad-jwt" {
		t.Errorf("expected access_token 'wallpad-jwt', got %v", body["access_token"])
	}
	if body["expires_in"] != float64(3600) {
		t.Errorf("expected expires_in 3600, got %v", body["expires_in"])
	}
	// token_type 등 부가 필드는 반환되지 않아야 한다(access_token·expires_in 만 노출).
	if _, ok := body["token_type"]; ok {
		t.Errorf("token_type must not be exposed in broker response: %v", body)
	}
}

// TestBootstrapToken_UntrustedNetworkDenied verifies a public source IP (XFF first hop) is 403'd
// before any client_credentials exchange — the network gate.
func TestBootstrapToken_UntrustedNetworkDenied(t *testing.T) {
	s := newBootstrapServer(t, "http://unused.invalid")
	req := httptest.NewRequest(http.MethodGet, "/api/wallpad/bootstrap-token", nil)
	req.Header.Set("X-Forwarded-For", "203.0.113.9") // 공인 IP = 신뢰 밖
	w := httptest.NewRecorder()
	s.handleWallpadBootstrapToken(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d", w.Code)
	}
}

// TestBootstrapToken_RemoteAddrFallbackDenied pins the no-XFF fallback: an untrusted RemoteAddr
// (no X-Forwarded-For header) is denied. Guards the SplitHostPort path used when Tyk is absent.
func TestBootstrapToken_RemoteAddrFallbackDenied(t *testing.T) {
	s := newBootstrapServer(t, "http://unused.invalid")
	req := httptest.NewRequest(http.MethodGet, "/api/wallpad/bootstrap-token", nil)
	req.RemoteAddr = "203.0.113.9:5555" // 공인 IP, XFF 없음
	w := httptest.NewRecorder()
	s.handleWallpadBootstrapToken(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for untrusted RemoteAddr, got %d", w.Code)
	}
}

// TestBootstrapToken_MultiCIDRListMatchesSecondRange verifies the comma-separated CIDR list:
// a caller IP outside the first range but inside a later range (Docker private subnet) is trusted.
func TestBootstrapToken_MultiCIDRListMatchesSecondRange(t *testing.T) {
	auth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"wallpad-jwt","token_type":"Bearer","expires_in":3600}`))
	}))
	defer auth.Close()
	s := newBootstrapServer(t, auth.URL)
	GlobalConfig.WallpadBootstrapTrustedCIDR = "127.0.0.0/8,172.16.0.0/12" // loopback + Docker 사설망
	req := httptest.NewRequest(http.MethodGet, "/api/wallpad/bootstrap-token", nil)
	req.Header.Set("X-Forwarded-For", "172.18.0.5") // 2번째 CIDR(Docker bridge) 내부
	w := httptest.NewRecorder()
	s.handleWallpadBootstrapToken(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 for IP in second CIDR, got %d", w.Code)
	}
}

// TestBootstrapToken_EmptyCIDRFailsClosed verifies an empty/unset trusted-CIDR config fails closed
// (500, no token) rather than fail-open.
func TestBootstrapToken_EmptyCIDRFailsClosed(t *testing.T) {
	s := newBootstrapServer(t, "http://unused.invalid")
	GlobalConfig.WallpadBootstrapTrustedCIDR = "" // 미설정
	req := httptest.NewRequest(http.MethodGet, "/api/wallpad/bootstrap-token", nil)
	req.Header.Set("X-Forwarded-For", "10.1.2.3")
	w := httptest.NewRecorder()
	s.handleWallpadBootstrapToken(w, req)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 (fail-closed) for empty CIDR, got %d", w.Code)
	}
}

// TestBootstrapToken_MethodNotAllowed verifies the route is GET-only.
func TestBootstrapToken_MethodNotAllowed(t *testing.T) {
	s := newBootstrapServer(t, "http://unused.invalid")
	req := httptest.NewRequest(http.MethodPost, "/api/wallpad/bootstrap-token", nil)
	req.Header.Set("X-Forwarded-For", "10.1.2.3")
	w := httptest.NewRecorder()
	s.handleWallpadBootstrapToken(w, req)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", w.Code)
	}
}
