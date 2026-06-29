package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// (a) DELETE는 비-simple 메서드라 브라우저가 OPTIONS 프리플라이트를 보낸다 — 공유 cors() 가
// Access-Control-Allow-Methods 에 DELETE(및 PUT)를 싣지 않으면 SPA에서 엔드포인트가 도달 불가
// (모든 단위 테스트는 핸들러 직호출이라 이 래퍼를 우회 → 프로덕션 하드 브레이크 잠복).
func TestCORS_AllowsDeleteAndPutPreflight(t *testing.T) {
	h := withCORS(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodOptions, "/api/member-profiles/u-1", nil))

	if rec.Code != http.StatusNoContent {
		t.Fatalf("preflight expected 204, got %d", rec.Code)
	}
	methods := rec.Header().Get("Access-Control-Allow-Methods")
	for _, m := range []string{"GET", "PUT", "DELETE"} {
		if !strings.Contains(methods, m) {
			t.Errorf("Access-Control-Allow-Methods missing %s (got %q)", m, methods)
		}
	}
}

// (b) RFC 9470 step-up: critical 부족 시 authorize 가 403 + WWW-Authenticate 를 발행하지만, cors 가
// Access-Control-Expose-Headers 에 그 헤더를 싣지 않으면 브라우저가 JS(SDK fetchWithStepUp)에 노출하지 않아
// 승격 모달이 안 뜬다(critical 작업 전건 잠복 브레이크 — 핸들러 직호출 단위 테스트는 이 래퍼를 우회).
func TestCORS_ExposesWWWAuthenticate(t *testing.T) {
	h := withCORS(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusForbidden) })
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/api/extensions", nil))
	if got := rec.Header().Get("Access-Control-Expose-Headers"); !strings.Contains(got, "WWW-Authenticate") {
		t.Fatalf("Access-Control-Expose-Headers missing WWW-Authenticate (got %q) — step-up 모달 미표시", got)
	}
}

// M7 계정 생명주기 백엔드 (DESIGN D19 §5·§7 · D26 잔여 #4):
//   (a) DELETE /api/member-profiles/{user_id} — admin.deleteUser(SDK 직접) 후 Gateway 미러 정리.
//   (b) 재미러/로스터 status 게이트 — DELETED 익명화 묘비 제외(member_lifecycle_filter_test.go 형제).

// seedMemberMirror populates every per-user mirror that DELETE must purge: profiles +
// messenger_routing + presence Hash 필드 + presence_devices 행.
func seedMemberMirror(t *testing.T, s *GatewayServer, userID string) {
	t.Helper()
	ctx := context.Background()
	if err := GlobalRedis.client.HSet(ctx, "omnihub:state:home:profiles", userID, `{"diet":"vegan"}`).Err(); err != nil {
		t.Fatalf("seed profiles: %v", err)
	}
	GlobalRedis.client.HSet(ctx, "omnihub:state:home:messenger_routing", userID, `{"accounts":{}}`)
	GlobalRedis.client.HSet(ctx, presenceStateKey, userID, `{"present":true,"last_seen":"2026-01-01T00:00:00Z"}`)
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO presence_devices (token_hash, user_id, device_id, home_bssids, created_at) VALUES (?,?,?,?,?)`,
		"hash-"+userID, userID, "dev-"+userID, "[]", "2026-01-01T00:00:00Z"); err != nil {
		t.Fatalf("seed presence_devices: %v", err)
	}
}

func deleteMemberReq(callerID string, scopes ...string) *http.Request {
	req := httptest.NewRequest(http.MethodDelete, "/api/member-profiles/u-del", nil)
	req.Header.Set("X-User-Id", callerID)
	req.Header.Set("X-User-Scopes", tykScopes(scopes...))
	return req
}

func mirrorHas(t *testing.T, key, field string) bool {
	t.Helper()
	ex, _ := GlobalRedis.client.HExists(context.Background(), key, field).Result()
	return ex
}

func presenceDeviceCount(t *testing.T, s *GatewayServer, userID string) int {
	t.Helper()
	var n int
	if err := s.db.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM presence_devices WHERE user_id = ?`, userID).Scan(&n); err != nil {
		t.Fatalf("count presence_devices: %v", err)
	}
	return n
}

// (a) DELETE purges every mirror for the target and leaves other members untouched.
func TestDeleteMemberProfile_PurgesMirrorAndPresence(t *testing.T) {
	s, cleanup := newPresenceServer(t)
	defer cleanup()
	seedMemberMirror(t, s, "u-del")
	seedMemberMirror(t, s, "u-keep")

	rec := httptest.NewRecorder()
	s.handleMemberProfiles(rec, deleteMemberReq("admin-1", "omnihub:resident", "admin:*"))

	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d (%s)", rec.Code, rec.Body.String())
	}
	for _, key := range []string{"omnihub:state:home:profiles", "omnihub:state:home:messenger_routing", presenceStateKey} {
		if mirrorHas(t, key, "u-del") {
			t.Errorf("%s still has u-del after delete", key)
		}
		if !mirrorHas(t, key, "u-keep") {
			t.Errorf("%s lost u-keep (over-purge)", key)
		}
	}
	if n := presenceDeviceCount(t, s, "u-del"); n != 0 {
		t.Errorf("presence_devices still has %d rows for u-del", n)
	}
	if n := presenceDeviceCount(t, s, "u-keep"); n != 1 {
		t.Errorf("presence_devices lost u-keep rows (got %d)", n)
	}
}

// (a) DELETE must publish profile_updated — HDEL messenger_routing alone does NOT rebuild the
// messenger reverse-index (routing.py rebuilds only on profile_updated). Without this, a deleted
// member's (provider,external_id)→user mapping stays live and inbound messages route to the
// anonymized ghost (L2 bug class — same resurrection (b) prevents, in the messenger mirror).
func TestDeleteMemberProfile_PublishesProfileUpdated(t *testing.T) {
	s, cleanup := newPresenceServer(t)
	defer cleanup()
	seedMemberMirror(t, s, "u-del")

	sub := GlobalRedis.client.Subscribe(context.Background(), RedisChannelProfileUpdated)
	defer sub.Close()
	if _, err := sub.Receive(context.Background()); err != nil { // 구독 확정 대기
		t.Fatalf("subscribe: %v", err)
	}
	ch := sub.Channel()

	rec := httptest.NewRecorder()
	s.handleMemberProfiles(rec, deleteMemberReq("admin-1", "omnihub:resident", "admin:*"))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d (%s)", rec.Code, rec.Body.String())
	}

	select {
	case <-ch:
		// profile_updated 수신 — 소비자가 HGETALL REPLACE 로 역색인 재구성(purge 된 user 드롭)
	case <-time.After(2 * time.Second):
		t.Fatal("DELETE did not publish profile_updated → messenger reverse-index stays stale (L2 class)")
	}
}

// (a) DELETE on a user with no mirror is a 204 no-op (멱등 — call 2 of the web's two-call dance).
func TestDeleteMemberProfile_Idempotent(t *testing.T) {
	s, cleanup := newPresenceServer(t)
	defer cleanup()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, "/api/member-profiles/ghost-never-existed", nil)
	req.Header.Set("X-User-Id", "admin-1")
	req.Header.Set("X-User-Scopes", tykScopes("omnihub:resident", "admin:*"))
	s.handleMemberProfiles(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 on idempotent delete, got %d (%s)", rec.Code, rec.Body.String())
	}
}

// (a) DELETE is admin:*-only — a non-admin (even self) is 403 and nothing is purged.
func TestDeleteMemberProfile_RequiresAdmin(t *testing.T) {
	s, cleanup := newPresenceServer(t)
	defer cleanup()
	seedMemberMirror(t, s, "u-del")

	rec := httptest.NewRecorder()
	s.handleMemberProfiles(rec, deleteMemberReq("u-del", "omnihub:resident")) // non-admin, self

	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin delete, got %d (%s)", rec.Code, rec.Body.String())
	}
	if !mirrorHas(t, "omnihub:state:home:profiles", "u-del") {
		t.Errorf("profiles purged despite 403")
	}
}
