package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pbSupervisor "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/supervisor"
)

// adminAuthed sets Tyk-injected identity headers carrying admin:* (caregiver) scope.
func adminAuthed(req *http.Request) *http.Request {
	req.Header.Set("X-User-Id", "u-admin")
	req.Header.Set("X-User-Scopes", tykScopes("admin:*", "omnihub:resident"))
	return req
}

// GET /api/admin/system/containers 는 admin:* 전용 — 거주자 단독은 403(restart 내부는 admin 전용, D12 §3).
func TestAdminSystemContainersRequiresAdmin(t *testing.T) {
	s := extTestServer(&fakeSupervisorClient{containerStatusResp: &pbSupervisor.GetContainerStatusResponse{}})
	req := httptest.NewRequest(http.MethodGet, "/api/admin/system/containers", nil)
	req.Header.Set("X-User-Id", "u-1")
	req.Header.Set("X-User-Scopes", tykScopes("omnihub:resident")) // admin:* 없음
	rec := httptest.NewRecorder()
	s.handleAdminSystemContainers(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("resident-only → %d, want 403", rec.Code)
	}
}

// 성공: ListAll 텔레메트리를 그대로 노출 + crash_loop 파생(state=="restarting").
func TestAdminSystemContainersMapsAndDerivesBadge(t *testing.T) {
	fake := &fakeSupervisorClient{containerStatusResp: &pbSupervisor.GetContainerStatusResponse{
		Containers: []*pbSupervisor.ContainerStatus{
			{Name: "gateway", State: "running", RestartCount: 0},
			{Name: "matter", State: "restarting", RestartCount: 9, LastExitCode: 1, LastFailedAt: "2026-06-25T00:00:00Z"},
		},
	}}
	s := extTestServer(fake)
	rec := httptest.NewRecorder()
	s.handleAdminSystemContainers(rec, adminAuthed(httptest.NewRequest(http.MethodGet, "/api/admin/system/containers", nil)))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200", rec.Code)
	}
	var resp struct {
		SupervisorReachable bool `json:"supervisor_reachable"`
		Containers          []struct {
			Name         string `json:"name"`
			RestartCount int64  `json:"restart_count"`
			LastExitCode int32  `json:"last_exit_code"`
			LastFailedAt string `json:"last_failed_at"`
			State        string `json:"state"`
			CrashLoop    bool   `json:"crash_loop"`
		} `json:"containers"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !resp.SupervisorReachable {
		t.Fatal("supervisor_reachable = false, want true")
	}
	if len(resp.Containers) != 2 {
		t.Fatalf("len = %d, want 2", len(resp.Containers))
	}
	by := map[string]int{}
	for i, c := range resp.Containers {
		by[c.Name] = i
	}
	gw := resp.Containers[by["gateway"]]
	if gw.CrashLoop || gw.State != "running" {
		t.Fatalf("gateway = %+v, want running/no-badge", gw)
	}
	mt := resp.Containers[by["matter"]]
	if !mt.CrashLoop || mt.RestartCount != 9 || mt.LastExitCode != 1 || mt.LastFailedAt != "2026-06-25T00:00:00Z" {
		t.Fatalf("matter = %+v, want crash_loop+9/1/ts", mt)
	}
}

// Supervisor 완전 다운(RPC Unavailable) = liveness 문제 → supervisor_reachable:false (페이지는 정상, D12 §3 watch-the-watcher).
func TestAdminSystemContainersSupervisorDown(t *testing.T) {
	s := extTestServer(&fakeSupervisorClient{err: status.Error(codes.Unavailable, "supervisor unreachable")})
	rec := httptest.NewRecorder()
	s.handleAdminSystemContainers(rec, adminAuthed(httptest.NewRequest(http.MethodGet, "/api/admin/system/containers", nil)))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (degraded widget, not page error)", rec.Code)
	}
	var resp struct {
		SupervisorReachable bool  `json:"supervisor_reachable"`
		Containers          []any `json:"containers"`
	}
	_ = json.NewDecoder(rec.Body).Decode(&resp)
	if resp.SupervisorReachable {
		t.Fatal("supervisor_reachable = true, want false")
	}
	if len(resp.Containers) != 0 {
		t.Fatalf("containers len = %d, want 0", len(resp.Containers))
	}
}
