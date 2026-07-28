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
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func newCommissionServer(t *testing.T) (*GatewayServer, func()) {
	t.Helper()
	tempDir, err := os.MkdirTemp("", "omnihub_commission_test_*")
	if err != nil {
		t.Fatalf("tempdir: %v", err)
	}
	GlobalConfig = &Config{DBPath: filepath.Join(tempDir, "gw.db")}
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

// ── credential 2종 분기 (svc-matter DM2 §1) ───────────────────────────────────

// TestBuildCommissionRequest_CredentialMatrix pins the field-presence discrimination between
// the iOS (pairing_code) and Android (passcode+ip+port) credential groups. 문자열 모양 추측이
// 아니라 **필드 존재**로만 분기해야 하며, 두 그룹 동시/전무는 모두 400 사유다.
func TestBuildCommissionRequest_CredentialMatrix(t *testing.T) {
	cases := []struct {
		name      string
		code      string
		passcode  uint32
		ip        string
		port      uint32
		wantErr   string // "" = 성공 기대
		wantOnNet bool
	}{
		{name: "iOS QR payload", code: "MT:Y.K9042C00KA0648G00"},
		{name: "iOS manual code", code: "3497-011-2332"},
		{name: "iOS 공백만 → 미제공 취급", code: "   ", wantErr: "missing_credential"},
		{name: "둘 다 없음", wantErr: "missing_credential"},
		{name: "둘 다 있음", code: "MT:ABC", passcode: 20202021, ip: "192.168.1.42", port: 5540, wantErr: "ambiguous_credential"},

		{name: "Android 전체", passcode: 20202021, ip: "192.168.1.42", port: 5540, wantOnNet: true},
		{name: "Android IPv6 GUA", passcode: 20202021, ip: "fd12:3456:789a::abcd", port: 5540, wantOnNet: true},
		{name: "Android 주소 생략 → mDNS 폴백", passcode: 20202021, wantOnNet: true},

		{name: "passcode 범위 초과", passcode: 99999999, ip: "192.168.1.42", port: 5540, wantErr: "invalid_passcode"},
		{name: "zone suffix 거부", passcode: 20202021, ip: "fe80::1%30", port: 5540, wantErr: "invalid_ip"},
		{name: "link-local 거부", passcode: 20202021, ip: "fe80::1", port: 5540, wantErr: "invalid_ip"},
		{name: "IP 문법 오류", passcode: 20202021, ip: "not-an-ip", port: 5540, wantErr: "invalid_ip"},
		{name: "ip 만 있고 port 없음", passcode: 20202021, ip: "192.168.1.42", wantErr: "invalid_address"},
		{name: "port 만 있고 ip 없음", passcode: 20202021, port: 5540, wantErr: "invalid_address"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, code, _ := buildCommissionRequest(tc.code, tc.passcode, tc.ip, tc.port, 0, 0)
			if tc.wantErr != "" {
				if req != nil {
					t.Fatalf("expected rejection %q, got a request", tc.wantErr)
				}
				if code != tc.wantErr {
					t.Errorf("error code = %q, want %q", code, tc.wantErr)
				}
				return
			}
			if req == nil {
				t.Fatalf("expected a request, got rejection %q", code)
			}
			if got := req.GetOnNetwork() != nil; got != tc.wantOnNet {
				t.Errorf("on_network branch = %v, want %v", got, tc.wantOnNet)
			}
			if !tc.wantOnNet && req.GetPairingCode() == "" {
				t.Error("iOS branch must carry a non-empty pairing_code")
			}
		})
	}
}

// TestBuildCommissionRequest_AndroidFieldsPreserved verifies the Android credential reaches the
// proto verbatim — matter.js 는 ip+port 로 knownAddress 를 만들고 vid/pid 는 mDNS 폴백 필터다.
func TestBuildCommissionRequest_AndroidFieldsPreserved(t *testing.T) {
	req, _, _ := buildCommissionRequest("", 20202021, " 192.168.1.42 ", 5540, 65521, 32769)
	if req == nil {
		t.Fatal("expected a request")
	}
	on := req.GetOnNetwork()
	if on == nil {
		t.Fatal("expected on_network credential")
	}
	if on.Passcode != 20202021 || on.Ip != "192.168.1.42" || on.Port != 5540 {
		t.Errorf("address/passcode mangled: %+v", on)
	}
	if on.VendorId != 65521 || on.ProductId != 32769 {
		t.Errorf("vid/pid dropped: vid=%d pid=%d", on.VendorId, on.ProductId)
	}
}

// ── 단일 in-flight 잠금 (svc-matter DM2 §1-1 안 1) ────────────────────────────

func TestCommissionGate_SingleInflight(t *testing.T) {
	var g commissionGate

	if _, ok := g.acquire("a"); !ok {
		t.Fatal("first acquire must succeed")
	}
	prev, ok := g.acquire("b")
	if ok {
		t.Fatal("second acquire must be rejected while 'a' is in flight")
	}
	if prev != "a" {
		t.Errorf("409 must report the holder id, got %q", prev)
	}

	// 남의 잠금은 풀지 못한다 — TTL 만료 후 재선점된 잠금을 늦은 결과가 해제하는 것을 막는 규약.
	g.release("b")
	if _, ok := g.acquire("c"); ok {
		t.Fatal("release with a foreign id must not free the gate")
	}

	g.release("a")
	if _, ok := g.acquire("c"); !ok {
		t.Fatal("acquire must succeed after the holder released")
	}
}

func TestCommissionGate_ExpiresAfterTTL(t *testing.T) {
	var g commissionGate
	if _, ok := g.acquire("stale"); !ok {
		t.Fatal("first acquire must succeed")
	}
	// 결과 이벤트가 끝내 오지 않는 경우(Matter 프로세스 소실) 유령 잠금이 남지 않아야 한다.
	g.deadline = time.Now().Add(-time.Second)
	if _, ok := g.acquire("fresh"); !ok {
		t.Fatal("expired gate must be re-acquirable")
	}
}

// ── 진행 상태 조회 (REST 단독 실패 관측 경로) ─────────────────────────────────

func statusReq(commissionID string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "/api/devices/commission/"+commissionID, nil)
	req.Header.Set("X-User-Id", "u-1")
	req.Header.Set("X-User-Scopes", tykScopes("omnihub:resident"))
	return req
}

func TestCommissionStatus_LifecycleStates(t *testing.T) {
	server, done := newCommissionServer(t)
	defer done()
	ctx := context.Background()

	cases := []struct {
		name       string
		stored     string
		wantStatus string
		wantOK     bool
		wantNode   string
		wantErrMsg string
	}{
		{name: "pending", stored: `{"status":"pending"}`, wantStatus: "pending"},
		{name: "ready", stored: `{"status":"ready","node_id":"node-42"}`, wantStatus: "ready", wantOK: true, wantNode: "node-42"},
		{name: "failed", stored: `{"status":"failed","reason":"TIMEOUT"}`, wantStatus: "failed", wantErrMsg: "TIMEOUT"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id := "cid-" + tc.name
			if err := GlobalRedis.client.Set(ctx, "omnihub:state:device:commission:"+id, tc.stored, 0).Err(); err != nil {
				t.Fatalf("seed: %v", err)
			}
			rec := httptest.NewRecorder()
			server.handleCommissionStatus(rec, statusReq(id), id)
			if rec.Code != http.StatusOK {
				t.Fatalf("expected 200, got %d (%s)", rec.Code, rec.Body.String())
			}

			var got map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("response is not JSON: %v", err)
			}
			if got["status"] != tc.wantStatus {
				t.Errorf("status = %v, want %v", got["status"], tc.wantStatus)
			}
			if got["success"] != tc.wantOK {
				t.Errorf("success = %v, want %v", got["success"], tc.wantOK)
			}
			if tc.wantNode != "" && got["node_id"] != tc.wantNode {
				t.Errorf("node_id = %v, want %v", got["node_id"], tc.wantNode)
			}
			if tc.wantErrMsg != "" {
				// 실패 사유는 REST 단독 경로의 유일한 진단 정보라 반드시 실려야 한다.
				errObj, _ := got["error"].(map[string]any)
				if errObj == nil || errObj["message"] != tc.wantErrMsg {
					t.Errorf("error payload = %v, want message %q", got["error"], tc.wantErrMsg)
				}
			}
		})
	}
}

// TestCommissionStatus_UnknownIDIs404 — 미지의 id 와 TTL 만료를 구분하지 않는다.
func TestCommissionStatus_UnknownIDIs404(t *testing.T) {
	server, done := newCommissionServer(t)
	defer done()

	rec := httptest.NewRecorder()
	server.handleCommissionStatus(rec, statusReq("nope"), "nope")
	if rec.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", rec.Code)
	}
	// 오류도 JSON 이어야 한다 — 클라이언트가 본문 없는 응답을 파싱하지 못해 오판하는 것을 막는다.
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("error body must be JSON: %v", err)
	}
	if body["success"] != false {
		t.Errorf("error envelope must carry success=false, got %v", body["success"])
	}
}

func TestCommissionStatus_NonResidentForbidden(t *testing.T) {
	server, done := newCommissionServer(t)
	defer done()

	req := httptest.NewRequest(http.MethodGet, "/api/devices/commission/x", nil)
	req.Header.Set("X-User-Id", "u-1")
	req.Header.Set("X-User-Scopes", tykScopes())
	rec := httptest.NewRecorder()
	server.handleCommissionStatus(rec, req, "x")
	if rec.Code != http.StatusForbidden {
		t.Errorf("expected 403, got %d", rec.Code)
	}
}
