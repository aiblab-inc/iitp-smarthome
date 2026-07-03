package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
)

// handleSpaces processes CRUD requests for home spaces (spaces)
func (s *GatewayServer) handleSpaces(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	switch r.Method {
	case http.MethodGet:
		// resident clearance (omnihub:resident)
		if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
			return
		}

		clientETag := r.Header.Get("If-None-Match")
		if data, etag, valid := s.spacesCache.get(); valid {
			w.Header().Set("ETag", etag)
			if clientETag == etag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_, _ = w.Write(data)
			return
		}

		snapshot, err := GetHomeProfileSnapshot(ctx, s.db)
		if err != nil {
			log.Error("Failed to fetch spaces snapshot", "err", err)
			http.Error(w, "Failed to retrieve spaces list", http.StatusInternalServerError)
			return
		}

		data, _ := json.Marshal(snapshot.Spaces)
		etag := computeETag(data)
		s.spacesCache.set(data, etag)
		w.Header().Set("ETag", etag)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(data)

	case http.MethodPost:
		// resident clearance (omnihub:resident)
		if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
			return
		}

		var body struct {
			Name string `json:"name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Name == "" {
			http.Error(w, "Bad Request: name is required", http.StatusBadRequest)
			return
		}

		// id 는 서버가 생성한다(불투명·안정 — 자동화·기기가 space_id 를 참조하므로 이름
		// 변경에도 불변, D19 §5 갭B). 클라가 보낸 id 는 무시한다(서버 권위). 매 POST 는
		// append-only(중복 이름 허용) — 마법사 재진입 멱등은 클라 reconcile(GET→리스트→
		// 낱개 POST/DELETE) 책임(frontend.md §11-12).
		id := "space-" + uuid.NewString()

		if err := CreateSpaceTx(ctx, s.db, id, body.Name); err != nil {
			log.Error("CreateSpaceTx failed", "err", err)
			http.Error(w, "Transaction failed: "+err.Error(), http.StatusInternalServerError)
			return
		}
		s.spacesCache.invalidate()

		jsonResponse(w, http.StatusCreated, map[string]string{"status": "space created", "id": id})

	case http.MethodPut:
		// resident clearance (omnihub:resident)
		if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
			return
		}

		parts := strings.Split(r.URL.Path, "/")
		if len(parts) < 4 || parts[3] == "" {
			http.Error(w, "Bad Request: space_id path variable is required", http.StatusBadRequest)
			return
		}
		spaceID := parts[3]

		var body struct {
			Name string `json:"name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Name == "" {
			http.Error(w, "Bad Request: name is required", http.StatusBadRequest)
			return
		}

		err := UpdateSpaceTx(ctx, s.db, spaceID, body.Name)
		if errors.Is(err, ErrSpaceNotFound) {
			http.Error(w, "Not Found: space does not exist", http.StatusNotFound)
			return
		}
		if err != nil {
			log.Error("UpdateSpaceTx failed", "space_id", spaceID, "err", err)
			http.Error(w, "Transaction failed: "+err.Error(), http.StatusInternalServerError)
			return
		}
		s.spacesCache.invalidate()

		jsonResponse(w, http.StatusOK, map[string]string{"status": "space updated"})

	case http.MethodDelete:
		// critical: 공간 삭제는 복구 불가 — omnihub:critical scope (elevation 필요)
		if _, ok := s.authorize(w, r, "omnihub:critical"); !ok {
			return
		}

		parts := strings.Split(r.URL.Path, "/")
		if len(parts) < 4 || parts[3] == "" {
			http.Error(w, "Bad Request: space_id path variable is required", http.StatusBadRequest)
			return
		}
		spaceID := parts[3]

		err := DeleteSpaceTx(ctx, s.db, spaceID)
		if errors.Is(err, ErrSpaceHasDevices) {
			// G1 가드: 배정 기기가 남은 공간 — 먼저 재배정 요구(§13-6 불변식).
			http.Error(w, "Conflict: reassign devices to another space before deleting", http.StatusConflict)
			return
		}
		if err != nil {
			log.Error("DeleteSpaceTx failed", "space_id", spaceID, "err", err)
			http.Error(w, "Transaction failed: "+err.Error(), http.StatusInternalServerError)
			return
		}
		s.spacesCache.invalidate()

		jsonResponse(w, http.StatusOK, map[string]string{"status": "space deleted"})

	default:
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
	}
}

// handleFloorplan — 평면도 geometry JSON 문서 CRUD (§13-6, JSON 전용). 인가 = 전부 resident
// (평면도=순수 enhancement·그리드 폴백 상존·재작도 용이라 삭제도 저위험 → critical 불요).
func (s *GatewayServer) handleFloorplan(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	switch r.Method {
	case http.MethodGet:
		if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
			return
		}
		data, version, found, err := GetFloorplan(ctx, s.db)
		if err != nil {
			log.Error("GetFloorplan failed", "err", err)
			http.Error(w, "Failed to retrieve floorplan", http.StatusInternalServerError)
			return
		}
		if !found {
			http.Error(w, "Not Found: no floorplan", http.StatusNotFound) // 프론트는 그리드/빈 캔버스 폴백
			return
		}
		// data 는 이미 JSON 문자열 → RawMessage 로 실어 이중 인코딩(string-in-string) 회피. 계약: res.data = CartesianData.
		jsonResponse(w, http.StatusOK, struct {
			Data    json.RawMessage `json:"data"`
			Version int             `json:"version"`
		}{Data: json.RawMessage(data), Version: version})

	case http.MethodPut:
		if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 2<<20) // 2MB 상한
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "Bad Request: body too large or unreadable", http.StatusBadRequest)
			return
		}
		// 경량 검증: JSON 객체 + canvas 치수 sane(유한·양수·과대 거부). 참조 무결성(point-id 존재)은 검증 안 함(편집기가 유효 문서 방출).
		var shape struct {
			Width  float64 `json:"width"`
			Height float64 `json:"height"`
		}
		if err := json.Unmarshal(raw, &shape); err != nil {
			http.Error(w, "Bad Request: invalid floorplan JSON", http.StatusBadRequest)
			return
		}
		if !(shape.Width > 0 && shape.Width < 10000 && shape.Height > 0 && shape.Height < 10000) {
			http.Error(w, "Bad Request: width/height must be finite meters in (0, 10000)", http.StatusBadRequest)
			return
		}
		version, err := PutFloorplan(ctx, s.db, string(raw))
		if err != nil {
			log.Error("PutFloorplan failed", "err", err)
			http.Error(w, "Transaction failed: "+err.Error(), http.StatusInternalServerError)
			return
		}
		publishFloorplanChanged(ctx, FloorplanChangedMsg{Type: "floorplan_changed", Scope: "geometry", Version: version, Action: "save"})
		jsonResponse(w, http.StatusOK, map[string]any{"status": "floorplan saved", "version": version})

	case http.MethodDelete:
		if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
			return
		}
		if err := DeleteFloorplan(ctx, s.db); err != nil {
			log.Error("DeleteFloorplan failed", "err", err)
			http.Error(w, "Transaction failed: "+err.Error(), http.StatusInternalServerError)
			return
		}
		publishFloorplanChanged(ctx, FloorplanChangedMsg{Type: "floorplan_changed", Scope: "geometry", Action: "delete"})
		jsonResponse(w, http.StatusOK, map[string]string{"status": "floorplan deleted"})

	default:
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
	}
}

// handlePlacement — 기기(node) 핀 좌표 PUT/DELETE (§13-6). 경로 = /api/devices/{node}/placement,
// handleDevices 에서 위임. 인가 = resident. space_id 는 건드리지 않는다(정합성 규약: placement=시각 오버레이).
func (s *GatewayServer) handlePlacement(w http.ResponseWriter, r *http.Request, nodeID string) {
	ctx := r.Context()
	if nodeID == "" {
		http.Error(w, "Bad Request: node_id is required", http.StatusBadRequest)
		return
	}

	switch r.Method {
	case http.MethodPut:
		if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
			return
		}
		var body struct {
			X *float64 `json:"x"` // 포인터 — 0(유효 좌표) vs 누락 구분
			Y *float64 `json:"y"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.X == nil || body.Y == nil {
			http.Error(w, "Bad Request: x and y are required", http.StatusBadRequest)
			return
		}
		x, y := *body.X, *body.Y
		if !(x >= 0 && x < 10000 && y >= 0 && y < 10000) { // 미터·sane 범위(NaN/Inf 거부)
			http.Error(w, "Bad Request: x/y must be finite meters in [0, 10000)", http.StatusBadRequest)
			return
		}
		if err := PutPlacement(ctx, s.db, nodeID, x, y); err != nil {
			log.Error("PutPlacement failed", "node_id", nodeID, "err", err)
			http.Error(w, "Transaction failed: "+err.Error(), http.StatusInternalServerError)
			return
		}
		publishFloorplanChanged(ctx, FloorplanChangedMsg{Type: "floorplan_changed", Scope: "placement", NodeID: nodeID, Action: "set"})
		jsonResponse(w, http.StatusOK, map[string]string{"status": "placement saved"})

	case http.MethodDelete:
		if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
			return
		}
		if err := DeletePlacement(ctx, s.db, nodeID); err != nil {
			log.Error("DeletePlacement failed", "node_id", nodeID, "err", err)
			http.Error(w, "Transaction failed: "+err.Error(), http.StatusInternalServerError)
			return
		}
		publishFloorplanChanged(ctx, FloorplanChangedMsg{Type: "floorplan_changed", Scope: "placement", NodeID: nodeID, Action: "remove"})
		jsonResponse(w, http.StatusOK, map[string]string{"status": "placement removed"})

	default:
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
	}
}

// handlePlacements — 세대 전체 기기 핀 좌표 GET (§13-6). 인가 = resident.
// geometry(GET /api/floorplan)와 분리된 read surface — placement-scope live-bound 신호 시 geometry
// 재-fetch 없이 핀만 갱신(churn 격리). 응답 = {placements:[{node_id,x,y}]}(없으면 빈 배열 → 그리드 폴백).
func (s *GatewayServer) handlePlacements(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
		return
	}
	placements, err := GetAllPlacements(r.Context(), s.db)
	if err != nil {
		log.Error("GetAllPlacements failed", "err", err)
		http.Error(w, "Failed to retrieve placements", http.StatusInternalServerError)
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{"placements": placements})
}

// publishFloorplanChanged emits the §13-6 live-bound signal (Stage 1). best-effort — DB write 는
// 이미 커밋됐으므로 발행 실패가 요청을 깨지 않는다(다음 GET 으로 수렴). Redis 브리지(Stage 2)가 팬아웃.
func publishFloorplanChanged(ctx context.Context, msg FloorplanChangedMsg) {
	payload, err := json.Marshal(msg)
	if err != nil {
		log.Warn("failed to marshal floorplan_changed signal", "err", err)
		return
	}
	pubCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := GlobalRedis.PublishFloorplanChanged(pubCtx, payload); err != nil {
		log.Warn("floorplan_changed publish failed (best-effort)", "scope", msg.Scope, "err", err)
	}
}

// publishDeviceRegistryChanged emits the device-registry live-bound signal (best-effort).
// space_id/label assign 직후 호출 — 수신 대시보드가 /api/devices refetch.
func publishDeviceRegistryChanged(ctx context.Context) {
	if GlobalRedis == nil {
		return
	}
	pubCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := GlobalRedis.PublishDeviceRegistryChanged(pubCtx, []byte(`{"type":"device_registry_changed"}`)); err != nil {
		log.Warn("device_registry_changed publish failed (best-effort)", "err", err)
	}
}

// FloorplanChangedMsg is the WS signal pushed to dashboards (월패드·웹) when floorplan geometry
// or a device pin changes (§13-6 live-bound). signal-only, scope-aware refetch (geometry·placement 분리):
// scope=geometry → GET /api/floorplan · scope=placement → GET /api/placements (geometry 재-fetch 회피).
type FloorplanChangedMsg struct {
	Type    string `json:"type"`              // 항상 "floorplan_changed"
	Scope   string `json:"scope"`             // "geometry" | "placement"
	Version int    `json:"version,omitempty"` // geometry: 새 floorplan version
	NodeID  string `json:"node_id,omitempty"` // placement: 대상 node
	Action  string `json:"action,omitempty"`  // "save"|"delete"(geometry) · "set"|"remove"(placement)
}
