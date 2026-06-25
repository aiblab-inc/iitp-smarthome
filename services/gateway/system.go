package main

import (
	"context"
	"net/http"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

// containerStateRestarting — Docker State.Status "restarting" = backoff 재시작 중(=지금 thrashing).
// 단일 스냅샷으로 신뢰 가능한 crash-loop 신호(누적 RestartCount 는 rate 미산출 — 정보로만 동봉, D12 §3).
const containerStateRestarting = "restarting"

// handleAdminSystemContainers — GET /api/admin/system/containers: 전 스택 컨테이너 재시작 텔레메트리
// (crash-loop 가시성, DESIGN D12 §3). **admin:* 전용** — 거주자 liveness(up/down)는 /api/health/services 가
// 이미 커버하고, "thrashing vs 깨끗한 다운" 구분(재시작 횟수·마지막 실패)만 admin 진단으로 가산한다.
// read-only(Supervisor inspect 만 — lifecycle 권위는 compose 불변).
//
// Supervisor 완전 다운(RPC Unavailable)은 RestartCount 가 아니라 **liveness 문제**이므로
// supervisor_reachable:false 로 표면화한다(watch-the-watcher — /admin/system 이 "Supervisor down" 렌더,
// sys:health:supervisor TTL 과 이중 백스톱). 페이지 자체는 정상 — 이 위젯만 degraded.
func (s *GatewayServer) handleAdminSystemContainers(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if _, ok := s.authorize(w, r, "admin:*"); !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), extGRPCTimeout)
	defer cancel()
	resp, err := s.supervisorClient.GetContainerStatus(ctx, &emptypb.Empty{})
	if err != nil {
		if status.Code(err) == codes.Unavailable {
			jsonResponse(w, http.StatusOK, map[string]any{"supervisor_reachable": false, "containers": []any{}})
			return
		}
		http.Error(w, "500 Internal: "+status.Convert(err).Message(), http.StatusInternalServerError)
		return
	}
	containers := make([]map[string]any, 0, len(resp.GetContainers()))
	for _, c := range resp.GetContainers() {
		containers = append(containers, map[string]any{
			"name":           c.GetName(),
			"restart_count":  c.GetRestartCount(),
			"last_exit_code": c.GetLastExitCode(),
			"last_failed_at": c.GetLastFailedAt(),
			"state":          c.GetState(),
			"crash_loop":     c.GetState() == containerStateRestarting,
		})
	}
	jsonResponse(w, http.StatusOK, map[string]any{"supervisor_reachable": true, "containers": containers})
}
