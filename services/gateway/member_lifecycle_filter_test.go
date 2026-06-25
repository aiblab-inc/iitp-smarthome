package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/shared-go/auth_s2s"
)

// (b) 재미러/로스터 status 게이트 — DELETED(익명화 묘비)를 제외한다(svc-gateway §299, DESIGN D19 §7).
// aib-auth SearchUsers는 status 무필터 전량 Find라 soft-delete 행(status=DELETED)이 잔존 →
// Gateway가 클라이언트 측에서 걸러야 삭제 고스트가 state:home:profiles·로스터에 부활하지 않는다.

// filterLiveProfiles drops only DELETED tombstones; non-DELETED (empty/unknown 포함)는 보존한다
// (denylist — 실데이터 안전. allowlist는 status 부재 응답에서 실멤버를 숨길 위험).
func TestFilterLiveProfiles_ExcludesDeletedTombstones(t *testing.T) {
	in := []auth_s2s.S2sUserProfile{
		{ID: "a", Status: "ACTIVE"},
		{ID: "d", Status: "DELETED"},
		{ID: "i", Status: "INACTIVE"},
		{ID: "s", Status: "SUSPENDED"},
		{ID: "e", Status: ""}, // 미상/빈 status — 실멤버일 수 있어 보존(묘비만 제거)
	}
	out := filterLiveProfiles(in)
	if len(out) != 4 {
		t.Fatalf("expected 4 live profiles, got %d", len(out))
	}
	for _, u := range out {
		if u.Status == "DELETED" {
			t.Errorf("DELETED tombstone %s leaked through filter", u.ID)
		}
	}
}

func TestFilterLiveProfiles_EmptyAndNil(t *testing.T) {
	if out := filterLiveProfiles(nil); len(out) != 0 {
		t.Errorf("nil → expected empty, got %d", len(out))
	}
	allDead := []auth_s2s.S2sUserProfile{{ID: "x", Status: "DELETED"}, {ID: "y", Status: "DELETED"}}
	if out := filterLiveProfiles(allDead); len(out) != 0 {
		t.Errorf("all-DELETED → expected empty, got %d", len(out))
	}
}

// (b) ListMemberProfiles (admin 로스터)도 DELETED 묘비를 반환하지 않는다 — caregiver가 익명화된
// deleted-{id}@deleted 고스트를 보지 않도록.
func TestListMemberProfiles_ExcludesDeletedTombstone(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"svc","token_type":"Bearer","expires_in":3600}`))
		case "/internal/users/search":
			_, _ = w.Write([]byte(`{"data":[
				{"id":"u-1","name":"아빠","status":"ACTIVE","profile_data":{}},
				{"id":"u-del","name":"deleted-u-del","status":"DELETED","profile_data":{}},
				{"id":"u-2","name":"엄마","status":"INACTIVE","profile_data":{}}
			],"total":3,"total_pages":1,"page":1,"take":50}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewAuthS2SClient(srv.URL, "gateway-s2s", "secret")
	profiles, err := c.ListMemberProfiles(context.Background())
	if err != nil {
		t.Fatalf("ListMemberProfiles: %v", err)
	}
	if len(profiles) != 2 {
		t.Fatalf("expected 2 live profiles (DELETED excluded), got %d", len(profiles))
	}
	for _, p := range profiles {
		if p.ID == "u-del" || p.Status == "DELETED" {
			t.Errorf("DELETED tombstone %s leaked into roster", p.ID)
		}
	}
}

// (b) ListMembers (월패드 chat 이름 선택기, GET /api/wallpad/members) — DELETED 묘비를 노출하면
// 삭제된 세대원이 선택 가능한 chat 신원으로 남는다(D19 §7 "멤버선택 UI" 불변식, 세 번째 SearchUsers 소비자).
func TestListMembers_ExcludesDeletedTombstone(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"svc","token_type":"Bearer","expires_in":3600}`))
		case "/internal/users/search":
			_, _ = w.Write([]byte(`{"data":[
				{"id":"u-1","name":"아빠","status":"ACTIVE"},
				{"id":"u-del","name":"deleted-u-del@deleted","status":"DELETED"}
			],"total":2,"total_pages":1,"page":1,"take":50}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewAuthS2SClient(srv.URL, "gateway-s2s", "secret")
	members, err := c.ListMembers(context.Background())
	if err != nil {
		t.Fatalf("ListMembers: %v", err)
	}
	if len(members) != 1 {
		t.Fatalf("expected 1 live member (DELETED excluded), got %d", len(members))
	}
	if members[0].ID != "u-1" {
		t.Errorf("expected only u-1 to survive, got %+v", members)
	}
}
