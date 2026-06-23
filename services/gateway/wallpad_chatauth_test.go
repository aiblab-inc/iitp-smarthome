package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// chatAuthMock stands in for aib-auth across the §2.9 ③④ exchange. It records what the OTT
// issue call received so tests can assert the PIN token was forwarded as a user Bearer.
type chatAuthMock struct {
	srv           *httptest.Server
	pinStatus     int    // status for /internal/token/pin
	pinBody       string // body for /internal/token/pin
	ottAuthHeader string // Authorization seen at /auth/ott/issue
	ottScope      string // scope seen at /auth/ott/issue
}

func newChatAuthMock(t *testing.T, pinStatus int, pinBody string) *chatAuthMock {
	t.Helper()
	m := &chatAuthMock{pinStatus: pinStatus, pinBody: pinBody}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/auth/token": // S2S service token (IssuePinToken proactive getToken)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"svc-tok","token_type":"Bearer","expires_in":3600}`))
		case "/internal/token/pin": // ③ PIN delegation
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(m.pinStatus)
			_, _ = w.Write([]byte(m.pinBody))
		case "/auth/ott/issue": // ④ OTT mint (user Bearer = PIN token)
			m.ottAuthHeader = r.Header.Get("Authorization")
			var body struct {
				Scope string `json:"scope"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			m.ottScope = body.Scope
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"token":"the-ott","expires_at":"2026-06-21T10:00:00Z"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	return m
}

func newChatAuthServer(t *testing.T, m *chatAuthMock) *GatewayServer {
	t.Helper()
	GlobalConfig = &Config{MockAuth: false, WallpadS2SClientID: "wallpad-s2s"}
	return &GatewayServer{s2sClient: NewAuthS2SClient(m.srv.URL, "gateway-s2s", "secret")}
}

func wallpadChatAuthReq(bodyJSON string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/api/wallpad/chat-auth", strings.NewReader(bodyJSON))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-User-Role", "SERVICE")
	req.Header.Set("X-Client-Id", "wallpad-s2s")
	return req
}

// TestChatAuth_HappyPath verifies ②③④: wallpad → {user_id,pin} → OTT only (PIN token never
// leaks), and the OTT issue used the PIN token as a user Bearer with the WS scope.
func TestChatAuth_HappyPath(t *testing.T) {
	m := newChatAuthMock(t, http.StatusOK,
		`{"access_token":"pin-user-token","token_type":"Bearer","expires_in":600,"scopes":["omnihub:resident"]}`)
	defer m.srv.Close()
	server := newChatAuthServer(t, m)

	rec := httptest.NewRecorder()
	server.handleWallpadChatAuth(rec, wallpadChatAuthReq(`{"user_id":"u-1","pin":"1234"}`))

	res := rec.Result()
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", res.StatusCode)
	}
	var body map[string]any
	if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body["token"] != "the-ott" {
		t.Errorf("expected OTT 'the-ott', got %v", body["token"])
	}
	// PIN token must never appear in the response.
	if raw, _ := json.Marshal(body); strings.Contains(string(raw), "pin-user-token") {
		t.Errorf("PIN token leaked into response: %s", raw)
	}
	// ④ must have used the PIN token as the user Bearer, with the WS OTT scope.
	if m.ottAuthHeader != "Bearer pin-user-token" {
		t.Errorf("OTT issue Bearer = %q, want 'Bearer pin-user-token'", m.ottAuthHeader)
	}
	if m.ottScope != "tmp:auth:ws:execute" {
		t.Errorf("OTT issue scope = %q, want tmp:auth:ws:execute", m.ottScope)
	}
}

// TestChatAuth_PinErrorPropagated verifies a PIN-domain error (invalid_pin) is surfaced with
// its stable code and status — and is NOT retried/masked.
func TestChatAuth_PinErrorPropagated(t *testing.T) {
	m := newChatAuthMock(t, http.StatusUnauthorized, `{"error":"invalid_pin","message":"PIN이 올바르지 않습니다"}`)
	defer m.srv.Close()
	server := newChatAuthServer(t, m)

	rec := httptest.NewRecorder()
	server.handleWallpadChatAuth(rec, wallpadChatAuthReq(`{"user_id":"u-1","pin":"0000"}`))

	res := rec.Result()
	defer res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 (PIN domain), got %d", res.StatusCode)
	}
	var body map[string]any
	_ = json.NewDecoder(res.Body).Decode(&body)
	if body["error"] != "invalid_pin" {
		t.Errorf("expected error code invalid_pin, got %v", body["error"])
	}
	if m.ottAuthHeader != "" {
		t.Errorf("OTT issue must NOT be called after PIN failure, but saw Bearer %q", m.ottAuthHeader)
	}
}

// TestChatAuth_NonWallpadForbidden verifies the endpoint is wallpad-device-only.
func TestChatAuth_NonWallpadForbidden(t *testing.T) {
	m := newChatAuthMock(t, http.StatusOK, `{"access_token":"x"}`)
	defer m.srv.Close()
	server := newChatAuthServer(t, m)

	// A regular user (no SERVICE/wallpad headers) must be rejected before any PIN delegation.
	req := httptest.NewRequest(http.MethodPost, "/api/wallpad/chat-auth", strings.NewReader(`{"user_id":"u-1","pin":"1234"}`))
	req.Header.Set("X-User-Id", "user-real")
	req.Header.Set("X-User-Scopes", tykScopes("omnihub:resident"))

	rec := httptest.NewRecorder()
	server.handleWallpadChatAuth(rec, req)

	res := rec.Result()
	defer res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("expected 403 for non-wallpad caller, got %d", res.StatusCode)
	}
}

// TestChatAuth_BadRequests verifies method + body validation.
func TestChatAuth_BadRequests(t *testing.T) {
	m := newChatAuthMock(t, http.StatusOK, `{"access_token":"x"}`)
	defer m.srv.Close()
	server := newChatAuthServer(t, m)

	// GET → 405
	getReq := httptest.NewRequest(http.MethodGet, "/api/wallpad/chat-auth", nil)
	getReq.Header.Set("X-User-Role", "SERVICE")
	getReq.Header.Set("X-Client-Id", "wallpad-s2s")
	rec := httptest.NewRecorder()
	server.handleWallpadChatAuth(rec, getReq)
	if rec.Result().StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("expected 405 for GET, got %d", rec.Result().StatusCode)
	}

	// missing pin → 400
	rec = httptest.NewRecorder()
	server.handleWallpadChatAuth(rec, wallpadChatAuthReq(`{"user_id":"u-1"}`))
	if rec.Result().StatusCode != http.StatusBadRequest {
		t.Errorf("expected 400 for missing pin, got %d", rec.Result().StatusCode)
	}
}
