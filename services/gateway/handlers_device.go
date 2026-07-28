package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	pbMatter "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/matter"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"
)

// maxSetupPasscode is the Matter setup passcode upper bound (0x5F5E0FE).
const maxSetupPasscode = 99_999_998

// commissionGateTTL 은 결과 이벤트가 끝내 도착하지 않는 경우(Matter 프로세스 소실 등)의
// 안전판이다. Matter 내부 커미셔닝 타임아웃 60초(DM2) + 여유.
const commissionGateTTL = 90 * time.Second

// commissionGate enforces the single in-flight commissioning invariant (svc-matter DM2 §1-1).
// 인메모리인 이유: Gateway 는 세대당 단일 인스턴스이고, 재시작 시 잠금이 풀리는 편(fail-open)이
// 유령 잠금으로 커미셔닝이 영구 차단되는 것보다 안전하다.
type commissionGate struct {
	mu       sync.Mutex
	id       string
	deadline time.Time
}

// acquire 는 선점 성공 시 ("", true), 이미 진행 중이면 (점유 중인 id, false) 를 돌려준다.
func (g *commissionGate) acquire(id string) (string, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.id != "" && time.Now().Before(g.deadline) {
		return g.id, false
	}
	g.id, g.deadline = id, time.Now().Add(commissionGateTTL)
	return "", true
}

// release 는 해당 id 가 여전히 점유 중일 때만 해제한다 — TTL 만료 후 다른 요청이 재선점한
// 잠금을 늦게 도착한 이전 결과가 푸는 것을 막는다.
func (g *commissionGate) release(id string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.id == id {
		g.id, g.deadline = "", time.Time{}
	}
}

// handleDevices retrieves unified list (Assigned SQLite + Unassigned Redis) and performs allocations
func (s *GatewayServer) handleDevices(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	// M7 게스트 출입: /api/devices/{node}/guest-access[/{user_index}] 위임
	dparts := strings.Split(strings.TrimSuffix(r.URL.Path, "/"), "/")
	if len(dparts) >= 5 && dparts[4] == "guest-access" {
		userIdx := ""
		if len(dparts) >= 6 {
			userIdx = dparts[5]
		}
		s.handleGuestAccess(w, r, dparts[3], userIdx)
		return
	}

	// 평면도 핀 좌표: /api/devices/{node}/placement (PUT 저장 / DELETE 제거) 위임 — §13-6.
	// assign 경로(PUT /api/devices/{node}/{ep})보다 먼저 분기해야 함(dparts[4] 가 숫자 ep 가 아닌 "placement").
	if len(dparts) >= 5 && dparts[4] == "placement" {
		s.handlePlacement(w, r, dparts[3])
		return
	}

	switch r.Method {
	case http.MethodGet:
		// resident clearance (omnihub:resident)
		if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
			return
		}

		clientETag := r.Header.Get("If-None-Match")
		if data, etag, valid := s.devicesCache.get(); valid {
			w.Header().Set("ETag", etag)
			if clientETag == etag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_, _ = w.Write(data)
			return
		}

		// 1. Fetch assigned registrations from SQLite
		snapshot, err := GetHomeProfileSnapshot(ctx, s.db)
		if err != nil {
			log.Error("Failed to fetch assigned devices", "err", err)
			http.Error(w, "Failed to retrieve devices", http.StatusInternalServerError)
			return
		}

		// 2. Fetch unassigned devices cached in 제어망 Redis (state:device:unassigned, Matter 소유)
		redisCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		unassignedMap, err := GlobalRedis.client.HGetAll(redisCtx, RedisKeyUnassignedDevice).Result()
		cancel()
		if err != nil {
			log.Warn("Failed to retrieve unassigned devices from Redis cache", "err", err)
		}

		type UnassignedDeviceDetail struct {
			NodeID   string `json:"node_id"`
			Metadata any    `json:"metadata"`
		}

		var unassignedList []UnassignedDeviceDetail
		for nodeID, rawJSON := range unassignedMap {
			var parsed any
			_ = json.Unmarshal([]byte(rawJSON), &parsed)
			unassignedList = append(unassignedList, UnassignedDeviceDetail{NodeID: nodeID, Metadata: parsed})
		}

		data, _ := json.Marshal(map[string]any{
			"assigned":   snapshot.DeviceRegistrations,
			"unassigned": unassignedList,
		})
		etag := computeETag(data)
		s.devicesCache.set(data, etag)
		w.Header().Set("ETag", etag)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(data)

	case http.MethodPut:
		// resident clearance (omnihub:resident) — 기기 라벨/공간 부분 갱신(partial). label·space_id 독립 운영:
		//   {label}=라벨만(공간 유지/없으면 미지정·제어 가능) · {space_id}=공간만(라벨 유지·이동) · 둘 다=온보딩.
		// Expected path format: /api/devices/{node_id}/{ep}
		if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
			return
		}

		parts := strings.Split(r.URL.Path, "/")
		if len(parts) < 5 || parts[3] == "" || parts[4] == "" {
			http.Error(w, "Bad Request: node_id and ep path variables are required", http.StatusBadRequest)
			return
		}
		nodeID := parts[3]
		var ep int32
		if _, err := fmt.Sscanf(parts[4], "%d", &ep); err != nil {
			http.Error(w, "Bad Request: ep must be a numeric integer", http.StatusBadRequest)
			return
		}

		// 포인터로 "미제공" vs "빈값" 구분. 미제공 필드는 기존 등록값 유지.
		var body struct {
			Label   *string `json:"label"`
			SpaceID *string `json:"space_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || (body.Label == nil && body.SpaceID == nil) {
			http.Error(w, "Bad Request: label 또는 space_id 중 하나 이상이 필요합니다", http.StatusBadRequest)
			return
		}
		if body.Label != nil && *body.Label == "" {
			http.Error(w, "Bad Request: label 은 빈 값일 수 없습니다", http.StatusBadRequest)
			return
		}

		// 부분 병합: 누락 필드는 현재 등록값 유지(미등록이면 빈값). space_id="" 는 의도적 미지정(이동/해제).
		var curLabel, curSpace string
		_ = s.db.QueryRowContext(ctx, "SELECT label, space_id FROM device_registrations WHERE node_id = ? AND ep = ?", nodeID, ep).Scan(&curLabel, &curSpace)
		mergedLabel := curLabel
		if body.Label != nil {
			mergedLabel = *body.Label
		}
		mergedSpace := curSpace
		if body.SpaceID != nil {
			mergedSpace = *body.SpaceID
		}

		err := AssignDeviceTx(ctx, s.db, nodeID, ep, mergedLabel, mergedSpace)
		if err != nil {
			log.Error("AssignDeviceTx failed", "node_id", nodeID, "ep", ep, "err", err)
			http.Error(w, "Transaction failed: "+err.Error(), http.StatusInternalServerError)
			return
		}
		s.devicesCache.invalidate()
		publishDeviceRegistryChanged(ctx)

		// 배정 시 centroid 핀 자동배치(§12-3 A·§594 ④, 모바일 옵션 A): 공간 배정이고(space_id 명시·비빈값)
		// placement 부재 & 그 공간에 평면도 방 존재 → 방 중심에 핀 자동 생성. best-effort(배정은 이미 성공).
		if body.SpaceID != nil && mergedSpace != "" {
			s.autoPlaceAtCentroid(ctx, nodeID, mergedSpace)
		}

		jsonResponse(w, http.StatusOK, map[string]string{"status": "device assigned successfully"})

	case http.MethodDelete:
		// critical: 기기 삭제는 복구 불가 — omnihub:critical scope (elevation 필요)
		// Expected path format: /api/devices/{node_id}
		if _, ok := s.authorize(w, r, "omnihub:critical"); !ok {
			return
		}

		parts := strings.Split(r.URL.Path, "/")
		if len(parts) < 4 || parts[3] == "" {
			http.Error(w, "Bad Request: node_id is required", http.StatusBadRequest)
			return
		}
		nodeID := parts[3]

		err := DeleteDeviceTx(ctx, s.db, nodeID)
		if err != nil {
			log.Error("DeleteDeviceTx failed", "node_id", nodeID, "err", err)
			http.Error(w, "Transaction failed: "+err.Error(), http.StatusInternalServerError)
			return
		}
		s.devicesCache.invalidate()

		jsonResponse(w, http.StatusOK, map[string]string{"status": "device registrations removed"})

	default:
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
	}
}

// commissionErr renders the canonical JSON error envelope for the commissioning routes
// (svc-gateway 기기 커미셔닝 흐름). 모바일 클라이언트가 본문 없는 http.Error 를 파싱하지
// 못해 2xx/비2xx 판정만으로 성공을 오인하는 것을 막으려 오류도 항상 JSON 으로 낸다.
func commissionErr(w http.ResponseWriter, code int, errCode, msg string) {
	jsonResponse(w, code, map[string]any{
		"success": false,
		"error":   map[string]string{"code": errCode, "message": msg},
	})
}

// handleCommission acts as an edge proxy to trigger Matter commissioning asynchronously (DM2).
//
// 요청 body 는 **플랫폼별 credential 2종 택1**이며 필드 존재로 분기한다(정본 svc-matter DM2 §1):
//   - iOS(MatterSupport)     : {"pairing_code": "MT:…"}      — 불투명 onboarding payload
//   - Android(Play Services) : {"passcode":N,"ip":"…","port":N} — discriminator 없음
//
// 두 그룹이 동시에 오거나 둘 다 없으면 400. 문자열 모양 추측 분기는 쓰지 않는다.
func (s *GatewayServer) handleCommission(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}

	// resident: 커미셔닝은 2026-06-22 critical→resident 하향(갭D). critical 5분 승급 토큰이
	// 느린·재시도 빈번한 커미셔닝 도중 만료되는 실패 모드 회피 + 커미셔닝=additive 저위험.
	// 나머지 4종(DELETE 기기·공간·게스트PIN·deprovision)은 critical 유지. 정본 auth.md §2.5·DESIGN D9 §2.
	if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
		return
	}

	var body struct {
		PairingCode string `json:"pairing_code"`
		Passcode    uint32 `json:"passcode"`
		IP          string `json:"ip"`
		Port        uint32 `json:"port"`
		VendorID    uint32 `json:"vendor_id"`
		ProductID   uint32 `json:"product_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		commissionErr(w, http.StatusBadRequest, "invalid_json", "Request body is not valid JSON.")
		return
	}

	req, errCode, errMsg := buildCommissionRequest(body.PairingCode, body.Passcode, body.IP, body.Port, body.VendorID, body.ProductID)
	if req == nil {
		commissionErr(w, http.StatusBadRequest, errCode, errMsg)
		return
	}

	if s.matterClient == nil {
		log.Error("Matter gRPC client was not initialized")
		commissionErr(w, http.StatusServiceUnavailable, "matter_unavailable",
			"Matter Service unavailable: connection failed during gateway startup.")
		return
	}

	// 단일 in-flight 강제(svc-matter DM2 §1-1 안 1). IP 없는 mDNS 폴백 경로는 복수
	// commissionable 기기 환경에서 대상을 오선택할 수 있고, 세대 단위 시스템이라 동시
	// 커미셔닝 수요 자체가 없다. 선점 실패 = 409.
	req.CommissionId = uuid.NewString()
	if prev, ok := s.commissionInflight.acquire(req.CommissionId); !ok {
		commissionErr(w, http.StatusConflict, "commissioning_in_progress",
			fmt.Sprintf("Another commissioning is already in progress (commission_id=%s).", prev))
		return
	}

	// Call Matter Service gRPC Commission API with 5s timeout (D8)
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	resp, err := s.matterClient.Commission(ctx, req)
	if err != nil {
		s.commissionInflight.release(req.CommissionId)
		log.Error("MatterService.Commission gRPC call failed", "err", err, "event", "device.commission_failed")
		commissionErr(w, http.StatusBadGateway, "matter_call_failed",
			fmt.Sprintf("Matter Commission call failed: %v", err))
		return
	}

	if !resp.Ok {
		s.commissionInflight.release(req.CommissionId)
		commissionErr(w, http.StatusInternalServerError, "matter_rejected",
			"Commission command rejected by Matter Controller.")
		return
	}

	// 202 Accepted — **접수이지 성공이 아니다**(DM2). 최종 판정은
	// GET /api/devices/commission/{commission_id} 또는 WS commissioning_result.
	jsonResponse(w, http.StatusAccepted, map[string]string{
		"commission_id": req.CommissionId,
		"status":        "commissioning_started",
		"details":       "Commissioning initiated. Poll GET /api/devices/commission/{commission_id} or await the commissioning_result WS event for the final outcome.",
	})
}

// buildCommissionRequest validates the credential pair and maps it onto the proto oneof.
// req==nil 이면 (errCode, errMsg) 가 채워진 400 사유다.
func buildCommissionRequest(pairingCode string, passcode uint32, ip string, port, vendorID, productID uint32) (*pbMatter.CommissionRequest, string, string) {
	pairingCode = strings.TrimSpace(pairingCode)
	hasCode := pairingCode != ""
	// passcode 단독으로 Android 경로를 식별한다 — ip/port 는 생략 가능(서버 mDNS 폴백).
	hasOnNetwork := passcode != 0

	switch {
	case hasCode && hasOnNetwork:
		return nil, "ambiguous_credential",
			"Provide either pairing_code (iOS) or passcode+ip+port (Android), not both."
	case !hasCode && !hasOnNetwork:
		return nil, "missing_credential",
			"One credential is required: pairing_code (iOS) or passcode+ip+port (Android)."
	case hasCode:
		return &pbMatter.CommissionRequest{
			Credential: &pbMatter.CommissionRequest_PairingCode{PairingCode: pairingCode},
		}, "", ""
	}

	// Android 경로 — Matter setup passcode 범위 검증(1..99,999,998 = 0x5F5E0FE).
	// 원문 passcode 는 로그·오류 본문에 남기지 않는다.
	if passcode > maxSetupPasscode {
		return nil, "invalid_passcode", "passcode is out of the valid Matter range (1..99999998)."
	}
	ip = strings.TrimSpace(ip)
	// zone suffix(fe80::1%30)는 단말 내부 interface index 라 서버에서 재사용 불가.
	// link-local 도 마찬가지로 서버에서 라우팅할 수 없다 — 둘 다 거절해 앱 계약을 강제한다.
	if ip != "" {
		if strings.Contains(ip, "%") {
			return nil, "invalid_ip", "ip must not carry an IPv6 zone suffix (e.g. %30); strip it on the client."
		}
		parsed := net.ParseIP(ip)
		if parsed == nil {
			return nil, "invalid_ip", "ip is not a valid IP literal."
		}
		if parsed.IsLinkLocalUnicast() {
			return nil, "invalid_ip", "link-local addresses (fe80::/10) are not reachable from the Matter controller; omit ip instead."
		}
	}
	if (ip == "") != (port == 0) {
		return nil, "invalid_address", "ip and port must be provided together, or both omitted (mDNS fallback)."
	}
	if port > 65535 {
		return nil, "invalid_port", "port is out of range."
	}

	return &pbMatter.CommissionRequest{
		Credential: &pbMatter.CommissionRequest_OnNetwork{OnNetwork: &pbMatter.OnNetworkAddr{
			Passcode:  passcode,
			Ip:        ip,
			Port:      port,
			VendorId:  vendorID,
			ProductId: productID,
		}},
	}, "", ""
}

// handleCommissionStatus serves GET /api/devices/commission/{commission_id}.
//
// **REST 단독으로 커미셔닝 실패를 관측하는 유일 경로**다(WS 를 쓰지 않는 모바일 전제).
// 상태 키의 writer 는 Matter Service 이며 Gateway 는 읽기만 한다(writer-owns, DM2 §1-1).
func (s *GatewayServer) handleCommissionStatus(w http.ResponseWriter, r *http.Request, commissionID string) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
		return
	}
	if commissionID == "" {
		commissionErr(w, http.StatusBadRequest, "missing_commission_id", "commission_id path segment is required.")
		return
	}
	if GlobalRedis == nil || GlobalRedis.client == nil {
		commissionErr(w, http.StatusServiceUnavailable, "redis_unavailable", "Commissioning state store is unavailable.")
		return
	}

	raw, err := GlobalRedis.client.Get(r.Context(), "omnihub:state:device:commission:"+commissionID).Result()
	if err != nil {
		// redis.Nil 및 그 외 오류 모두 404 — 미지의 id 와 TTL(10분) 만료를 구분하지 않는다.
		commissionErr(w, http.StatusNotFound, "unknown_commission_id",
			"No commissioning found for this id (unknown or expired).")
		return
	}

	var state struct {
		Status string `json:"status"`
		NodeID string `json:"node_id,omitempty"`
		Reason string `json:"reason,omitempty"`
	}
	if err := json.Unmarshal([]byte(raw), &state); err != nil {
		log.Error("Malformed commissioning state payload", "commission_id", commissionID, "err", err)
		commissionErr(w, http.StatusInternalServerError, "malformed_state", "Commissioning state payload is malformed.")
		return
	}

	out := map[string]any{
		"commission_id": commissionID,
		"status":        state.Status,
		"success":       state.Status == "ready",
	}
	if state.NodeID != "" {
		out["node_id"] = state.NodeID
	}
	if state.Status == "failed" {
		out["error"] = map[string]string{"code": "commissioning_failed", "message": state.Reason}
	}
	jsonResponse(w, http.StatusOK, out)
}

// handleControl routes a manual single-device control command directly to Matter
// (Agent 미경유, caller="user" — flow-device-event §2 / D21-11). Matter↓ 시 정제 503(X3).
func (s *GatewayServer) handleControl(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
		return
	}
	var body struct {
		NodeID        string         `json:"node_id"`
		EP            int32          `json:"ep"`
		CL            int32          `json:"cl"`
		Command       string         `json:"command"`
		Value         map[string]any `json:"value"`
		TransactionID string         `json:"transaction_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.NodeID == "" || body.Command == "" {
		http.Error(w, "Bad Request: node_id and command are required", http.StatusBadRequest)
		return
	}
	if s.matterClient == nil {
		http.Error(w, "Matter Service unavailable", http.StatusServiceUnavailable)
		return
	}

	params, _ := structpb.NewStruct(body.Value)
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	ctx = metadata.NewOutgoingContext(ctx, metadata.Pairs(
		"caller", "user",
		"x-request-id", r.Header.Get("X-Request-Id"),
		"x-correlation-id", r.Header.Get("X-Correlation-Id"),
	))

	resp, err := s.matterClient.InvokeCommand(ctx, &pbMatter.InvokeCommandRequest{
		NodeId: body.NodeID, Ep: body.EP, Cl: body.CL, Command: body.Command,
		Params: params, TransactionId: body.TransactionID,
	})
	if err != nil {
		log.Error("Control InvokeCommand failed", "node_id", body.NodeID, "err", err)
		http.Error(w, fmt.Sprintf("Matter control failed: %v", err), matterErrToHTTP(err))
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{"ok": resp.Ok, "error": resp.Error, "queued": resp.Queued})
}

// handleGuestAccess proxies DoorLock guest time-limited access to Matter (M7, 인가 G1 critical).
//
//	POST   /api/devices/{node}/guest-access             → GrantGuestAccess (PIN 응답으로만 반환)
//	DELETE /api/devices/{node}/guest-access/{user_index} → RevokeGuestAccess
func (s *GatewayServer) handleGuestAccess(w http.ResponseWriter, r *http.Request, nodeID, userIndexStr string) {
	if _, ok := s.authorize(w, r, "omnihub:critical"); !ok {
		return
	}
	if nodeID == "" {
		http.Error(w, "Bad Request: node_id required", http.StatusBadRequest)
		return
	}
	if s.matterClient == nil {
		http.Error(w, "Matter Service unavailable", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	switch r.Method {
	case http.MethodPost:
		var body struct {
			EP        int32  `json:"ep"`
			GuestName string `json:"guest_name"`
			StartTs   int64  `json:"start_ts"`
			EndTs     int64  `json:"end_ts"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.GuestName == "" || body.StartTs == 0 || body.EndTs == 0 {
			http.Error(w, "Bad Request: guest_name, start_ts, end_ts are required", http.StatusBadRequest)
			return
		}
		if body.EP == 0 {
			body.EP = 1
		}
		resp, err := s.matterClient.GrantGuestAccess(ctx, &pbMatter.GrantGuestAccessRequest{
			NodeId: nodeID, Ep: body.EP, GuestName: body.GuestName, StartTs: body.StartTs, EndTs: body.EndTs,
		})
		if err != nil {
			log.Error("GrantGuestAccess failed", "node_id", nodeID, "err", err, "event", "guest.grant_failed")
			http.Error(w, fmt.Sprintf("GrantGuestAccess failed: %v", err), matterErrToHTTP(err))
			return
		}
		jsonResponse(w, http.StatusOK, map[string]any{
			"ok": resp.Ok, "error": resp.Error, "pin": resp.Pin,
			"user_index": resp.UserIndex, "credential_index": resp.CredentialIndex, "year_day_index": resp.YearDayIndex,
		})

	case http.MethodDelete:
		if userIndexStr == "" {
			http.Error(w, "Bad Request: user_index required", http.StatusBadRequest)
			return
		}
		var userIndex int32
		if _, err := fmt.Sscanf(userIndexStr, "%d", &userIndex); err != nil {
			http.Error(w, "Bad Request: user_index must be numeric", http.StatusBadRequest)
			return
		}
		var ep int32 = 1
		if epq := r.URL.Query().Get("ep"); epq != "" {
			_, _ = fmt.Sscanf(epq, "%d", &ep)
		}
		resp, err := s.matterClient.RevokeGuestAccess(ctx, &pbMatter.RevokeGuestAccessRequest{
			NodeId: nodeID, Ep: ep, UserIndex: userIndex,
		})
		if err != nil {
			log.Error("RevokeGuestAccess failed", "node_id", nodeID, "err", err, "event", "guest.revoke_failed")
			http.Error(w, fmt.Sprintf("RevokeGuestAccess failed: %v", err), matterErrToHTTP(err))
			return
		}
		jsonResponse(w, http.StatusOK, map[string]any{"ok": resp.Ok, "error": resp.Error})

	default:
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
	}
}

// matterErrToHTTP maps a Matter gRPC call failure to a refined HTTP status (X3, ipc §8.4).
// 호출 실패가 곧 게이트(헬스 선검사 없음·TOCTOU 회피): dead=UNAVAILABLE 즉시 / hung=DEADLINE → 503.
func matterErrToHTTP(err error) int {
	if st, ok := status.FromError(err); ok {
		switch st.Code() {
		case codes.Unavailable, codes.DeadlineExceeded:
			return http.StatusServiceUnavailable
		}
	}
	return http.StatusBadGateway
}
