package main

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/shared-go/health"
)

// handleSetupStatus aggregates the first-run readiness signals into a resumable status
// (D19 §4 · svc-gateway.md §56, D26 #7). KEYLESS (토큰 전 단계 — 마법사 진입 감지):
//
//	GET /api/setup/status → {configured, missing:[admin|address|spaces]}
//	configured = bootstrapped(aib-auth) ∧ address(household) ∧ spaces>0
//
// 웰패드/마법사는 1콜로 재개 지점을 안다. 로직은 Gateway에 두고 프론트는 얇게 유지한다.
func (s *GatewayServer) handleSetupStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "405 Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	ctx := r.Context()

	bootstrapped, err := s.s2sClient.IsBootstrapped(ctx)
	if err != nil {
		log.Error("setup/status: aib-auth bootstrap check failed", "err", err)
		http.Error(w, "503 Service Unavailable: cannot determine bootstrap status", http.StatusServiceUnavailable)
		return
	}

	hh, err := GetHouseholdSnapshot(ctx, s)
	if err != nil {
		log.Error("setup/status: household read failed", "err", err)
		http.Error(w, "500 Internal Server Error", http.StatusInternalServerError)
		return
	}
	hasAddress := hh["address"] != ""

	var spaceCount int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM spaces").Scan(&spaceCount); err != nil {
		log.Error("setup/status: spaces count failed", "err", err)
		http.Error(w, "500 Internal Server Error", http.StatusInternalServerError)
		return
	}

	// missing[]는 비어도 []로 직렬화되도록 non-nil 초기화.
	missing := []string{}
	if !bootstrapped {
		missing = append(missing, "admin")
	}
	if !hasAddress {
		missing = append(missing, "address")
	}
	if spaceCount == 0 {
		missing = append(missing, "spaces")
	}
	// 비게이팅 코어 health 요약(동봉) — first-run 클라이언트(keyless·토큰 전)가 1콜로
	// "설정됐나(configured) + 서비스 떴나(core)"를 안다. configured는 health에 영향받지 않는다
	// (온보딩 완료는 런타임 가동과 별개; 온보딩 자체는 코어서비스 불요). best-effort·bounded.
	// ⚠️ keyless 경로이므로 **coarse `overall` 롤업만** 노출한다(per-service/확장 이름 열거 금지 —
	// 무인증 정보노출 방지, 보안리뷰 2026-06-21). 상세 `{services}`는 resident-gated
	// `/api/health/services`에 유지(sibling-path gate parity).
	hctx, hcancel := context.WithTimeout(ctx, 2*time.Second)
	overall, _ := s.coreHealthSummary(hctx)["overall"].(string)
	hcancel()

	jsonResponse(w, http.StatusOK, map[string]any{
		"configured": len(missing) == 0,
		"missing":    missing,
		"core":       map[string]any{"overall": overall},
	})
}

// handleHealthServices aggregates self-heartbeat liveness for human display
// (거주자 상태판 — 기계 게이팅 아님; Agent는 sys:health 직접 폴링).
// 정본: ipc-contracts §8.3 / redis-keys §8.
//   - 열거 = 고정 코어(agent·matter·scheduler) ∪ HKEYS sys:services (dedup, SCAN 회피).
//   - gateway·agent는 sys:services 미등록(엣지·허브) → gateway는 응답 가능=self up.
//   - 각 sys:health:{name} pipelined EXISTS.
//   - overall 롤업: 필수 3종(agent·matter·scheduler)↓=down / 그 외(ext-tools·확장)↓=degraded / 전부=healthy.
func (s *GatewayServer) handleHealthServices(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s.coreHealthSummary(ctx))
}

// coreHealthSummary aggregates self-heartbeat liveness for the core services (∪ 등록 확장)
// into a display rollup (svc-gateway §8.3): {services:{name:bool}, overall}. gateway=self
// (응답 가능=생존). required core = agent·matter·scheduler(down 1+ → overall "down"), 확장만
// 죽으면 "degraded". Best-effort·nil-safe: Redis 미구성/nil이면 services={gateway:true},
// overall="unknown"을 반환해 호출자(특히 keyless setup/status)가 실패하지 않게 한다.
func (s *GatewayServer) coreHealthSummary(ctx context.Context) map[string]any {
	statuses := map[string]bool{"gateway": true} // self: 응답 가능 = 생존
	if GlobalRedis == nil || GlobalRedis.client == nil {
		return map[string]any{"services": statuses, "overall": "unknown"}
	}

	svcs := []string{"agent", "matter", "scheduler"}
	seen := map[string]bool{"agent": true, "matter": true, "scheduler": true, "gateway": true}
	if extKeys, err := GlobalRedis.client.HKeys(ctx, "omnihub:sys:services").Result(); err == nil {
		for _, k := range extKeys {
			if !seen[k] {
				svcs = append(svcs, k)
				seen[k] = true
			}
		}
	}
	for k, v := range health.Statuses(ctx, GlobalRedis.client, svcs) {
		statuses[k] = v
	}
	statuses["gateway"] = true

	// overall 롤업 (§8.3)
	required := map[string]bool{"agent": true, "matter": true, "scheduler": true}
	down, degraded := false, false
	for name, alive := range statuses {
		if alive {
			continue
		}
		if required[name] {
			down = true
		} else {
			degraded = true
		}
	}
	overall := "healthy"
	if down {
		overall = "down"
	} else if degraded {
		overall = "degraded"
	}
	return map[string]any{"services": statuses, "overall": overall}
}
