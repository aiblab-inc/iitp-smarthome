package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// memberProfileMock stands in for aib-auth's /internal profile surface (B3) + search + token.
type memberProfileMock struct {
	srv         *httptest.Server
	putBody     string // last PUT body seen at /internal/users/{id}/profile
	putUserPath string // which user the PUT targeted
}

func newMemberProfileMock(t *testing.T) *memberProfileMock {
	t.Helper()
	m := &memberProfileMock{}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"svc","token_type":"Bearer","expires_in":3600}`))
		case r.URL.Path == "/internal/users/search":
			_, _ = w.Write([]byte(`{"data":[
				{"id":"u-1","name":"아빠","profile_data":{"diet":"vegan"}},
				{"id":"u-2","name":"엄마","profile_data":{"meds":"none"}}
			],"total":2,"total_pages":1,"page":1,"take":50}`))
		case strings.HasPrefix(r.URL.Path, "/internal/users/") && strings.HasSuffix(r.URL.Path, "/profile"):
			if r.Method == http.MethodPut {
				b, _ := io.ReadAll(r.Body)
				m.putBody = string(b)
				m.putUserPath = r.URL.Path
			}
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/internal/users/"), "/profile")
			_, _ = w.Write([]byte(`{"id":"` + id + `","name":"테스터","profile_data":{"diet":"vegan"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	return m
}

func memberProfileServer(t *testing.T, m *memberProfileMock) *GatewayServer {
	t.Helper()
	GlobalConfig = &Config{MockAuth: false, WallpadS2SClientID: "wallpad-s2s"}
	GlobalRedis = &RedisService{client: nil} // mirror writes error→log, never panic (existing pattern)
	return &GatewayServer{s2sClient: NewAuthS2SClient(m.srv.URL, "gateway-s2s", "secret")}
}

func adminReq(method, path, body string) *http.Request {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-User-Id", "admin-1")
	req.Header.Set("X-User-Scopes", tykScopes("omnihub:resident", "admin:*"))
	return req
}

func selfReq(method, userID, path, body string) *http.Request {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-User-Id", userID)
	req.Header.Set("X-User-Scopes", tykScopes("omnihub:resident"))
	return req
}

// TestMemberProfiles_AdminList verifies GET /api/member-profiles (admin:* list).
func TestMemberProfiles_AdminList(t *testing.T) {
	m := newMemberProfileMock(t)
	defer m.srv.Close()
	server := memberProfileServer(t, m)

	rec := httptest.NewRecorder()
	server.handleMemberProfiles(rec, adminReq(http.MethodGet, "/api/member-profiles", ""))
	if rec.Result().StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for admin list, got %d", rec.Result().StatusCode)
	}
	var body struct {
		Profiles []map[string]any `json:"profiles"`
	}
	_ = json.NewDecoder(rec.Result().Body).Decode(&body)
	if len(body.Profiles) != 2 {
		t.Errorf("expected 2 profiles, got %d", len(body.Profiles))
	}
}

// TestMemberProfiles_ListForbiddenForNonAdmin verifies the list is admin:*-only.
func TestMemberProfiles_ListForbiddenForNonAdmin(t *testing.T) {
	m := newMemberProfileMock(t)
	defer m.srv.Close()
	server := memberProfileServer(t, m)

	rec := httptest.NewRecorder()
	server.handleMemberProfiles(rec, selfReq(http.MethodGet, "u-1", "/api/member-profiles", ""))
	if rec.Result().StatusCode != http.StatusForbidden {
		t.Errorf("expected 403 for non-admin list, got %d", rec.Result().StatusCode)
	}
}

// TestMemberProfiles_SelfGet verifies a resident can GET their own profile via /{user_id}.
func TestMemberProfiles_SelfGet(t *testing.T) {
	m := newMemberProfileMock(t)
	defer m.srv.Close()
	server := memberProfileServer(t, m)

	rec := httptest.NewRecorder()
	server.handleMemberProfiles(rec, selfReq(http.MethodGet, "u-1", "/api/member-profiles/u-1", ""))
	if rec.Result().StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for self GET, got %d", rec.Result().StatusCode)
	}
}

// TestMemberProfiles_OtherForbidden verifies a non-admin cannot read another member's profile.
func TestMemberProfiles_OtherForbidden(t *testing.T) {
	m := newMemberProfileMock(t)
	defer m.srv.Close()
	server := memberProfileServer(t, m)

	rec := httptest.NewRecorder()
	server.handleMemberProfiles(rec, selfReq(http.MethodGet, "u-1", "/api/member-profiles/u-2", ""))
	if rec.Result().StatusCode != http.StatusForbidden {
		t.Errorf("expected 403 reading another member's profile, got %d", rec.Result().StatusCode)
	}
}

// TestMemberProfiles_AdminGetsOther verifies admin:* can read any member's profile.
func TestMemberProfiles_AdminGetsOther(t *testing.T) {
	m := newMemberProfileMock(t)
	defer m.srv.Close()
	server := memberProfileServer(t, m)

	rec := httptest.NewRecorder()
	server.handleMemberProfiles(rec, adminReq(http.MethodGet, "/api/member-profiles/u-2", ""))
	if rec.Result().StatusCode != http.StatusOK {
		t.Errorf("expected 200 for admin reading other, got %d", rec.Result().StatusCode)
	}
}

// TestMemberProfiles_SelfPut verifies self PUT performs the B3 merge (profile_data forwarded).
func TestMemberProfiles_SelfPut(t *testing.T) {
	m := newMemberProfileMock(t)
	defer m.srv.Close()
	server := memberProfileServer(t, m)

	rec := httptest.NewRecorder()
	server.handleMemberProfiles(rec, selfReq(http.MethodPut, "u-1", "/api/member-profiles/u-1", `{"profile_data":{"diet":"halal"}}`))
	if rec.Result().StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for self PUT, got %d", rec.Result().StatusCode)
	}
	if !strings.Contains(m.putBody, "halal") {
		t.Errorf("PUT body not forwarded to B3: %q", m.putBody)
	}
	if m.putUserPath != "/internal/users/u-1/profile" {
		t.Errorf("PUT targeted wrong user: %q", m.putUserPath)
	}
}

// TestMemberProfiles_AdminPutsOther verifies the core M6 caregiver action: admin:* edits
// ANOTHER member's profile (B3 merge forwarded to that member's /internal path).
func TestMemberProfiles_AdminPutsOther(t *testing.T) {
	m := newMemberProfileMock(t)
	defer m.srv.Close()
	server := memberProfileServer(t, m)

	rec := httptest.NewRecorder()
	server.handleMemberProfiles(rec, adminReq(http.MethodPut, "/api/member-profiles/u-2", `{"profile_data":{"meds":"insulin"}}`))
	if rec.Result().StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for admin editing another member, got %d", rec.Result().StatusCode)
	}
	if !strings.Contains(m.putBody, "insulin") {
		t.Errorf("admin PUT body not forwarded: %q", m.putBody)
	}
	if m.putUserPath != "/internal/users/u-2/profile" {
		t.Errorf("admin PUT targeted wrong user: %q", m.putUserPath)
	}
}

// TestMemberProfiles_RejectsPathTraversal verifies a user_id containing '/' is rejected (400)
// before any S2S call (no upstream URL pollution).
func TestMemberProfiles_RejectsPathTraversal(t *testing.T) {
	m := newMemberProfileMock(t)
	defer m.srv.Close()
	server := memberProfileServer(t, m)

	rec := httptest.NewRecorder()
	server.handleMemberProfiles(rec, adminReq(http.MethodGet, "/api/member-profiles/u-1/extra", ""))
	if rec.Result().StatusCode != http.StatusBadRequest {
		t.Errorf("expected 400 for path with extra segment, got %d", rec.Result().StatusCode)
	}
}

// TestMemberProfiles_MeAlias verifies /me resolves to the caller's own id.
func TestMemberProfiles_MeAlias(t *testing.T) {
	m := newMemberProfileMock(t)
	defer m.srv.Close()
	server := memberProfileServer(t, m)

	rec := httptest.NewRecorder()
	server.handleMemberProfiles(rec, selfReq(http.MethodPut, "u-9", "/api/member-profiles/me", `{"profile_data":{"nickname":"파파"}}`))
	if rec.Result().StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for /me PUT, got %d", rec.Result().StatusCode)
	}
	if m.putUserPath != "/internal/users/u-9/profile" {
		t.Errorf("/me must resolve to caller id u-9, got %q", m.putUserPath)
	}
}

// TestMemberProfiles_WallpadExcluded verifies the wallpad device session (no admin, no real
// user id) is structurally excluded from member profiles (§9-A).
func TestMemberProfiles_WallpadExcluded(t *testing.T) {
	m := newMemberProfileMock(t)
	defer m.srv.Close()
	server := memberProfileServer(t, m)

	req := httptest.NewRequest(http.MethodGet, "/api/member-profiles/u-1", nil)
	req.Header.Set("X-User-Role", "SERVICE")
	req.Header.Set("X-Client-Id", "wallpad-s2s")
	rec := httptest.NewRecorder()
	server.handleMemberProfiles(rec, req)
	if rec.Result().StatusCode != http.StatusForbidden {
		t.Errorf("expected 403 for wallpad device on member profile, got %d", rec.Result().StatusCode)
	}
}

// TestMemberProfiles_PutRequiresBody verifies a PUT without profile_data is 400.
func TestMemberProfiles_PutRequiresBody(t *testing.T) {
	m := newMemberProfileMock(t)
	defer m.srv.Close()
	server := memberProfileServer(t, m)

	rec := httptest.NewRecorder()
	server.handleMemberProfiles(rec, selfReq(http.MethodPut, "u-1", "/api/member-profiles/u-1", `{}`))
	if rec.Result().StatusCode != http.StatusBadRequest {
		t.Errorf("expected 400 for missing profile_data, got %d", rec.Result().StatusCode)
	}
}
