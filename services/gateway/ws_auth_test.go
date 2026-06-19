package main

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// WS in-band OTT 핸드셰이크 검증 (auth.md §2.1, svc-gateway.md §143-153).
// keyless 연결 후 첫 in-band auth·5초 데드라인·2초 verify·재인증 창·헤더우회 제거를 가드한다.

// newWSAuthHarness spins a mock auth-server + a /ws httptest server.
// good 토큰: "good-ott"→user-42, "other-ott"→user-99(다른 신원). 그 외: 403(inactive).
func newWSAuthHarness(t *testing.T) (wsURL string, cleanup func()) {
	t.Helper()
	mockAuth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"tok","expires_in":3600}`))
		case "/internal/ott/verify":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			w.Header().Set("Content-Type", "application/json")
			switch body["token"] {
			case "good-ott":
				_, _ = w.Write([]byte(`{"active":true,"user":{"id":"user-42","name":"홍길동"},"user_scopes":["omnihub:resident"]}`))
			case "other-ott":
				_, _ = w.Write([]byte(`{"active":true,"user":{"id":"user-99","name":"침입자"},"user_scopes":["omnihub:resident"]}`))
			default:
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"error":"invalid_token","message":"bad ott"}`))
			}
		default:
			// 비동기 프로필 캐싱(GetUserProfile)·기타 경로는 핸드셰이크와 무관 → 404로 graceful 실패.
			http.NotFound(w, r)
		}
	}))
	GlobalConfig = &Config{MockAuth: false}
	srv := &GatewayServer{s2sClient: NewAuthS2SClient(mockAuth.URL, "id", "secret")}
	ts := httptest.NewServer(http.HandlerFunc(srv.handleWebSocket))
	wsURL = "ws" + strings.TrimPrefix(ts.URL, "http")
	return wsURL, func() { ts.Close(); mockAuth.Close() }
}

func dialWS(t *testing.T, wsURL string) *websocket.Conn {
	t.Helper()
	c, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial failed: %v", err)
	}
	return c
}

func sendJSON(t *testing.T, c *websocket.Conn, v any) {
	t.Helper()
	if err := c.WriteJSON(v); err != nil {
		t.Fatalf("write failed: %v", err)
	}
}

func isTimeout(err error) bool {
	ne, ok := err.(net.Error)
	return ok && ne.Timeout()
}

// expectClosed: 서버가 연결을 닫았는지 확인(타임아웃이면 안 닫힌 것 → 실패).
func expectClosed(t *testing.T, c *websocket.Conn, what string) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, _, err := c.ReadMessage()
	if err == nil {
		t.Fatalf("%s: expected connection close, got a message", what)
	}
	if isTimeout(err) {
		t.Fatalf("%s: expected server to close connection, but it stayed open (read timed out)", what)
	}
}

// expectOpen: 서버가 연결을 유지하는지 확인(close 프레임이 오면 실패).
func expectOpen(t *testing.T, c *websocket.Conn, what string) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	_, _, err := c.ReadMessage()
	if err == nil {
		return // 메시지 수신 = 열림
	}
	if !isTimeout(err) {
		t.Fatalf("%s: expected connection to stay open, but it was closed: %v", what, err)
	}
}

func TestWSAuth_ValidHandshake(t *testing.T) {
	wsURL, cleanup := newWSAuthHarness(t)
	defer cleanup()
	c := dialWS(t, wsURL)
	defer c.Close()
	sendJSON(t, c, map[string]string{"type": "auth", "token": "good-ott"})
	expectOpen(t, c, "valid in-band auth")
}

func TestWSAuth_NoAuthWithinDeadline(t *testing.T) {
	orig := wsAuthDeadline
	wsAuthDeadline = 150 * time.Millisecond
	defer func() { wsAuthDeadline = orig }()

	wsURL, cleanup := newWSAuthHarness(t)
	defer cleanup()
	c := dialWS(t, wsURL)
	defer c.Close()
	// 인증 메시지를 보내지 않음 → 데드라인 후 close 되어야 함
	expectClosed(t, c, "no auth within deadline")
}

func TestWSAuth_InvalidOTT(t *testing.T) {
	wsURL, cleanup := newWSAuthHarness(t)
	defer cleanup()
	c := dialWS(t, wsURL)
	defer c.Close()
	sendJSON(t, c, map[string]string{"type": "auth", "token": "bad-ott"})
	expectClosed(t, c, "invalid OTT")
}

// 헤더/쿼리 우회 제거 검증: 첫 메시지가 auth가 아니면(예: 곧장 chat) 거부.
func TestWSAuth_FirstMessageNotAuth_NoBypass(t *testing.T) {
	wsURL, cleanup := newWSAuthHarness(t)
	defer cleanup()
	c := dialWS(t, wsURL)
	defer c.Close()
	sendJSON(t, c, map[string]string{"type": "chat", "message": "거실 불 켜줘"})
	expectClosed(t, c, "first message not auth (bypass attempt)")
}

// 재인증 시 다른 user_id로 신원 교체 시도 → 거부(close), ws_active refcount 정합 보호.
func TestWSAuth_ReauthIdentityMismatch(t *testing.T) {
	wsURL, cleanup := newWSAuthHarness(t)
	defer cleanup()
	c := dialWS(t, wsURL)
	defer c.Close()
	// 두 메시지를 연속 전송(순서 보존): 서버가 good-ott로 user-42 바인딩 후 other-ott(user-99)를 재인증으로 처리.
	// expectOpen을 끼우지 않는다 — read 타임아웃은 gorilla 연결을 손상시켜 이후 read 재사용이 불가하기 때문.
	sendJSON(t, c, map[string]string{"type": "auth", "token": "good-ott"})  // user-42 바인딩
	sendJSON(t, c, map[string]string{"type": "auth", "token": "other-ott"}) // user-99 → 불일치
	expectClosed(t, c, "re-auth identity mismatch")
}

// 재인증 창 만료 → close.
func TestWSAuth_ReAuthWindowExpiry(t *testing.T) {
	orig := wsReAuthWindow
	wsReAuthWindow = 200 * time.Millisecond
	defer func() { wsReAuthWindow = orig }()

	wsURL, cleanup := newWSAuthHarness(t)
	defer cleanup()
	c := dialWS(t, wsURL)
	defer c.Close()
	sendJSON(t, c, map[string]string{"type": "auth", "token": "good-ott"})
	// 창 내 재인증을 보내지 않음 → 만료 후 close
	expectClosed(t, c, "re-auth window expiry")
}

// 미인증 동시연결 상한 초과 → 즉시 close.
func TestWSAuth_UnauthConnectionCap(t *testing.T) {
	origCap := wsMaxUnauthConns
	origDL := wsAuthDeadline
	wsMaxUnauthConns = 2
	wsAuthDeadline = 5 * time.Second // 1·2번 연결이 데드라인 전에 살아있도록
	defer func() { wsMaxUnauthConns = origCap; wsAuthDeadline = origDL }()

	wsURL, cleanup := newWSAuthHarness(t)
	defer cleanup()

	// 인증하지 않은 채 상한(2)까지 연결 유지
	c1 := dialWS(t, wsURL)
	defer c1.Close()
	c2 := dialWS(t, wsURL)
	defer c2.Close()
	time.Sleep(50 * time.Millisecond) // 서버가 pending 카운트를 증가시킬 시간

	// 3번째는 상한 초과로 즉시 거부되어야 함
	c3 := dialWS(t, wsURL)
	defer c3.Close()
	expectClosed(t, c3, "unauthenticated connection cap exceeded")
}
