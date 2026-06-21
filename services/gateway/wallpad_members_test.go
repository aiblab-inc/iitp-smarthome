package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// mockAuthSearchServer stands in for aib-auth: issues an S2S token and serves a fixed
// user-search result whose rows carry PII (email/profile_data) that must NOT be projected.
func mockAuthSearchServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/auth/token":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"tok","token_type":"Bearer","expires_in":3600}`))
		case "/internal/users/search":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[
				{"id":"u-1","name":"아빠","email":"dad@omnihub.local","profile_data":{"pin_set":true}},
				{"id":"u-2","name":"엄마","email":"mom@omnihub.local","profile_data":{"secret":"x"}}
			],"total":2,"total_pages":1,"page":1,"take":50}`))
		default:
			http.NotFound(w, r)
		}
	}))
}

// TestWallpadMembers_ProjectsIdNameOnly verifies GET /api/wallpad/members returns the
// roster as {id,name} only (D26 #5) and never leaks PII (email/profile_data).
func TestWallpadMembers_ProjectsIdNameOnly(t *testing.T) {
	srv := mockAuthSearchServer(t)
	defer srv.Close()

	GlobalConfig = &Config{MockAuth: false, WallpadS2SClientID: "wallpad-s2s"}
	server := &GatewayServer{s2sClient: NewAuthS2SClient(srv.URL, "gateway-s2s", "secret")}

	// 월패드 baseline 세션(resident 매핑)으로 호출.
	req := httptest.NewRequest(http.MethodGet, "/api/wallpad/members", nil)
	req.Header.Set("X-User-Role", "SERVICE")
	req.Header.Set("X-Client-Id", "wallpad-s2s")

	rec := httptest.NewRecorder()
	server.handleWallpadMembers(rec, req)

	res := rec.Result()
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", res.StatusCode)
	}

	var body struct {
		Members []map[string]any `json:"members"`
	}
	if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(body.Members) != 2 {
		t.Fatalf("expected 2 members, got %d", len(body.Members))
	}
	for _, m := range body.Members {
		if m["id"] == "" || m["name"] == "" {
			t.Errorf("member missing id/name: %+v", m)
		}
		if _, leaked := m["email"]; leaked {
			t.Errorf("PII leak: email projected in roster: %+v", m)
		}
		if _, leaked := m["profile_data"]; leaked {
			t.Errorf("PII leak: profile_data projected in roster: %+v", m)
		}
	}
	if body.Members[0]["name"] != "아빠" {
		t.Errorf("unexpected first member name: %v", body.Members[0]["name"])
	}
}

// TestWallpadMembers_MethodNotAllowed verifies non-GET methods are rejected (405).
func TestWallpadMembers_MethodNotAllowed(t *testing.T) {
	GlobalConfig = &Config{MockAuth: false, WallpadS2SClientID: "wallpad-s2s"}
	server := &GatewayServer{s2sClient: NewAuthS2SClient("http://unused", "cid", "secret")}

	req := httptest.NewRequest(http.MethodPost, "/api/wallpad/members", nil)
	req.Header.Set("X-User-Role", "SERVICE")
	req.Header.Set("X-Client-Id", "wallpad-s2s")

	rec := httptest.NewRecorder()
	server.handleWallpadMembers(rec, req)

	res := rec.Result()
	defer res.Body.Close()
	if res.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("expected 405 for POST, got %d", res.StatusCode)
	}
}

// TestWallpadMembers_NonResidentForbidden verifies the resident gate: a request with no
// omnihub:resident scope (neither a resident user nor the wallpad) is denied (403).
func TestWallpadMembers_NonResidentForbidden(t *testing.T) {
	GlobalConfig = &Config{MockAuth: false, WallpadS2SClientID: "wallpad-s2s"}
	server := &GatewayServer{s2sClient: NewAuthS2SClient("http://unused", "cid", "secret")}

	req := httptest.NewRequest(http.MethodGet, "/api/wallpad/members", nil)
	req.Header.Set("X-User-Id", "user-outsider") // 신원은 있으나 scope 없음

	rec := httptest.NewRecorder()
	server.handleWallpadMembers(rec, req)

	res := rec.Result()
	defer res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("expected 403 for non-resident, got %d", res.StatusCode)
	}
}
