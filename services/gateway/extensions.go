package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	pbSupervisor "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/supervisor"
)

// 확장 라이프사이클 라우트(svc-gateway §102-107) — Gateway 는 웹 엣지·relay(확장 입력 미소유):
// 표시는 sys:extensions 1-hop 직독, 변경은 Supervisor narrow gRPC 중개. 인가=거주자(remove만 critical).
const sysExtensionsKey = "omnihub:sys:extensions"

// extChangedChannel — Supervisor 가 확장 라이프사이클 상태 변경 시 확장명을 발행(redis-keys §8·ipc-contracts §8.1).
const extChangedChannel = "omnihub:event:sys:extensions_changed"

// sysServicesKey — running 확장의 전체 manifest(ui 블록 포함, Supervisor HSET — redispub.go RegisterService).
// D32 확장 전용 UI 는 GetConfig 대신 여기서 manifest 를 1-hop 직독한다(env 자격증명 비노출 — 최소권한).
const sysServicesKey = "omnihub:sys:services"

// extEventPattern — relay 가 확장 이벤트를 발행하는 채널 패턴(event:ext:{name}:{type}, relay writer.go).
const extEventPattern = "omnihub:event:ext:*"

const extGRPCTimeout = 10 * time.Second

// handleExtensions dispatches GET(목록, resident)·POST(카탈로그 엔트리 추가, critical).
func (s *GatewayServer) handleExtensions(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.extList(w, r)
	case http.MethodPost:
		s.extAddCatalog(w, r)
	default:
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
	}
}

// extList — GET /api/extensions: 라이프사이클 상태 목록(HGETALL sys:extensions 1-hop).
func (s *GatewayServer) extList(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
		return
	}
	raw, err := GlobalRedis.client.HGetAll(r.Context(), sysExtensionsKey).Result()
	if err != nil {
		http.Error(w, "Internal error reading extensions", http.StatusInternalServerError)
		return
	}
	// 각 값은 Supervisor 발행 JSON 스냅샷 — 재인코딩 없이 그대로 전달(passthrough).
	out := make(map[string]json.RawMessage, len(raw))
	for name, snap := range raw {
		out[name] = json.RawMessage(snap)
	}
	jsonResponse(w, http.StatusOK, out)
}

// extAddCatalog — POST /api/extensions: 카탈로그 엔트리 추가(수동 entry JSON 입력, **critical**).
// body=entry 객체를 Struct 로 pass-through(Gateway 카탈로그 스키마 비인지) → Supervisor.AddCatalogEntry
// 가 단독 검증·`cataloged` 적재. 구조위반→400·중복명→409(extGRPCError).
// ⚠️ 수동 입력은 검증된 카탈로그 출처 인증을 우회 — image allowlist 미강제(supervisor 가 이름·버전·manifest·
// 필수env 만 검증, §8.5 divergence). allowlist 를 포기했으므로 **유일한 잔여 방어 = scope**: 임의 image_url
// (= 임의 코드 실행) 도입을 critical(elevate PASSWORD/MFA/PASSKEY)로 게이트해 홈오너로 제한한다 —
// 자녀·일반 resident·공용 월패드(PIN, 승격 불가)를 차단. remove(파괴적 deprovision)와 대칭.
// authorize 가 critical 결여 시 WWW-Authenticate 챌린지 발행 → SDK fetchWithStepUp 자동 승격·재시도.
func (s *GatewayServer) extAddCatalog(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authorize(w, r, "omnihub:critical"); !ok {
		return
	}
	var entry map[string]any
	if err := json.NewDecoder(r.Body).Decode(&entry); err != nil {
		http.Error(w, "Bad Request: invalid JSON body", http.StatusBadRequest)
		return
	}
	st, err := structpb.NewStruct(entry)
	if err != nil {
		http.Error(w, "Bad Request: entry not a valid JSON object: "+err.Error(), http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), extGRPCTimeout)
	defer cancel()
	if _, err := s.supervisorClient.AddCatalogEntry(ctx, &pbSupervisor.AddCatalogEntryRequest{Entry: st}); err != nil {
		extGRPCError(w, err)
		return
	}
	jsonResponse(w, http.StatusCreated, map[string]string{"status": "cataloged"})
}

// handleExtensionItem — /api/extensions/{name}[/config|/enable|/disable]:
//
//	GET {name}            → Supervisor.GetConfig (resident)
//	PUT {name}/config     → Supervisor.Provision (resident, env 전체 셋)
//	POST {name}/enable    → Supervisor.Enable (resident)
//	POST {name}/disable   → Supervisor.Disable (resident)
//	DELETE {name}         → Supervisor.Remove (critical — deprovision)
func (s *GatewayServer) handleExtensionItem(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/extensions/"), "/")
	if rest == "" {
		http.Error(w, "Bad Request: extension name required", http.StatusBadRequest)
		return
	}
	segs := strings.Split(rest, "/")
	name := segs[0]

	switch {
	case len(segs) == 1 && r.Method == http.MethodGet:
		s.extGetConfig(w, r, name)
	case len(segs) == 2 && segs[1] == "ui" && r.Method == http.MethodGet:
		s.extUI(w, r, name)
	case len(segs) == 1 && r.Method == http.MethodDelete:
		s.extRemove(w, r, name)
	case len(segs) == 2 && segs[1] == "config" && r.Method == http.MethodPut:
		s.extProvision(w, r, name)
	case len(segs) == 2 && segs[1] == "enable" && r.Method == http.MethodPost:
		s.extEnableDisable(w, r, name, true)
	case len(segs) == 2 && segs[1] == "disable" && r.Method == http.MethodPost:
		s.extEnableDisable(w, r, name, false)
	default:
		http.Error(w, "Not Found", http.StatusNotFound)
	}
}

func (s *GatewayServer) extGetConfig(w http.ResponseWriter, r *http.Request, name string) {
	if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), extGRPCTimeout)
	defer cancel()
	resp, err := s.supervisorClient.GetConfig(ctx, &pbSupervisor.NameRequest{Name: name})
	if err != nil {
		extGRPCError(w, err)
		return
	}
	out := map[string]any{
		"name":           name,
		"catalog":        resp.GetCatalog().AsMap(),
		"env_values":     resp.GetEnvValues(),
		"state":          strings.ToLower(resp.GetState().String()),
		"config_version": resp.GetConfigVersion(),
	}
	// 정적 manifest(tools/context/events) — admin 비-게이팅 표시용. 빈 문자열=미설정 → 필드 생략.
	// store 영속 JSON 을 재인코딩 없이 그대로 패스(handleExtensions 와 동형 passthrough).
	if mj := resp.GetManifestJson(); mj != "" {
		out["manifest"] = json.RawMessage(mj)
	}
	jsonResponse(w, http.StatusOK, out)
}

// extUI — GET /api/extensions/{name}/ui (resident): 확장 전용 UI 단일 fetch(D32, frontend.md §11-5-ui).
// 응답 {name, ui, slots:{slot:{field:<JSON>}}} = sys:services manifest 의 ui 블록 + ui 가 참조하는
// 슬롯별 state:ext:{name}:{slot} HGETALL — 전부 Redis 1-hop, Supervisor gRPC 미경유.
// GetConfig 미사용(env 자격증명 비노출 — 최소권한). sys:services 는 running 확장만 등록되므로
// (Supervisor RegisterService/DeregisterService) 미실행·미설치 확장은 균일하게 404 — 프론트 폴백 안내.
func (s *GatewayServer) extUI(w http.ResponseWriter, r *http.Request, name string) {
	if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
		return
	}
	mj, err := GlobalRedis.client.HGet(r.Context(), sysServicesKey, name).Result()
	if err == redis.Nil {
		http.Error(w, "404 Not Found: extension not running (or unknown)", http.StatusNotFound)
		return
	} else if err != nil {
		http.Error(w, "Internal error reading service registry", http.StatusInternalServerError)
		return
	}
	// ui 블록은 재인코딩 없이 passthrough — 슬롯 참조만 최소 파싱한다(extGetConfig manifest 와 동형).
	var manifest struct {
		UI json.RawMessage `json:"ui"`
	}
	if err := json.Unmarshal([]byte(mj), &manifest); err != nil || len(manifest.UI) == 0 || string(manifest.UI) == "null" {
		http.Error(w, "404 Not Found: extension declares no ui", http.StatusNotFound)
		return
	}
	var refs struct {
		HomeWidget *struct {
			Slot string `json:"slot"`
		} `json:"home_widget"`
		Page []struct {
			Slot string `json:"slot"`
		} `json:"page"`
	}
	if err := json.Unmarshal(manifest.UI, &refs); err != nil {
		http.Error(w, "Internal error: malformed ui block", http.StatusInternalServerError)
		return
	}
	slotSet := map[string]bool{}
	if refs.HomeWidget != nil && refs.HomeWidget.Slot != "" {
		slotSet[refs.HomeWidget.Slot] = true
	}
	for _, p := range refs.Page {
		if p.Slot != "" {
			slotSet[p.Slot] = true
		}
	}
	// 슬롯 Hash 는 JSON_PER_FIELD(relay PublishState) — 필드 값을 JSON 그대로 전달.
	// 미발행 슬롯(확장이 아직 publish_state 전) = 빈 객체 → 렌더러가 플레이스홀더 표시.
	slots := make(map[string]map[string]json.RawMessage, len(slotSet))
	for slot := range slotSet {
		key := "omnihub:state:ext:" + name + ":" + slot
		fields, err := GlobalRedis.client.HGetAll(r.Context(), key).Result()
		if err != nil {
			http.Error(w, "Internal error reading extension state", http.StatusInternalServerError)
			return
		}
		m := make(map[string]json.RawMessage, len(fields))
		for f, v := range fields {
			if json.Valid([]byte(v)) {
				m[f] = json.RawMessage(v)
			} else {
				// 방어: JSON 아닌 잔여 값은 문자열로 재인코딩(렌더러 파싱 실패 방지)
				b, _ := json.Marshal(v)
				m[f] = json.RawMessage(b)
			}
		}
		slots[slot] = m
	}
	jsonResponse(w, http.StatusOK, map[string]any{
		"name":  name,
		"ui":    manifest.UI,
		"slots": slots,
	})
}

func (s *GatewayServer) extProvision(w http.ResponseWriter, r *http.Request, name string) {
	if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
		return
	}
	var body struct {
		Env map[string]string `json:"env"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "Bad Request: invalid JSON body", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), extGRPCTimeout)
	defer cancel()
	resp, err := s.supervisorClient.Provision(ctx, &pbSupervisor.ProvisionRequest{Name: name, Env: body.Env})
	if err != nil {
		extGRPCError(w, err)
		return
	}
	// 내용 검증 실패(validation_failed)는 거부가 아니라 저장된 상태 — 200 + 바디로 사유 전달(§8.4).
	jsonResponse(w, http.StatusOK, map[string]any{
		"state":          strings.ToLower(resp.GetState().String()),
		"config_version": resp.GetConfigVersion(),
		"validation_msg": resp.GetValidationMsg(),
	})
}

func (s *GatewayServer) extEnableDisable(w http.ResponseWriter, r *http.Request, name string, enable bool) {
	if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), extGRPCTimeout)
	defer cancel()
	var err error
	if enable {
		_, err = s.supervisorClient.Enable(ctx, &pbSupervisor.NameRequest{Name: name})
	} else {
		_, err = s.supervisorClient.Disable(ctx, &pbSupervisor.NameRequest{Name: name})
	}
	if err != nil {
		extGRPCError(w, err)
		return
	}
	// 명령 수락(≠RUNNING — 실제 상태는 sys:extensions 비동기 관찰, §8.4).
	jsonResponse(w, http.StatusAccepted, map[string]string{"status": "accepted"})
}

func (s *GatewayServer) extRemove(w http.ResponseWriter, r *http.Request, name string) {
	// remove=critical(deprovision — 비밀·관리볼륨 영구 삭제, auth.md §2.5).
	if _, ok := s.authorize(w, r, "omnihub:critical"); !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), extGRPCTimeout)
	defer cancel()
	if _, err := s.supervisorClient.Remove(ctx, &pbSupervisor.NameRequest{Name: name}); err != nil {
		extGRPCError(w, err)
		return
	}
	jsonResponse(w, http.StatusOK, map[string]string{"status": "removed"})
}

// extGRPCError 는 Supervisor gRPC status code 를 HTTP 상태로 매핑한다(supervisor.proto 에러 모델).
func extGRPCError(w http.ResponseWriter, err error) {
	msg := status.Convert(err).Message()
	switch status.Code(err) {
	case codes.NotFound:
		http.Error(w, "404 Not Found: "+msg, http.StatusNotFound)
	case codes.AlreadyExists:
		http.Error(w, "409 Conflict: "+msg, http.StatusConflict)
	case codes.InvalidArgument:
		http.Error(w, "400 Bad Request: "+msg, http.StatusBadRequest)
	case codes.FailedPrecondition:
		http.Error(w, "409 Conflict: "+msg, http.StatusConflict)
	case codes.Unavailable:
		http.Error(w, "503 Service Unavailable: supervisor unreachable", http.StatusServiceUnavailable)
	default:
		http.Error(w, "500 Internal: "+msg, http.StatusInternalServerError)
	}
}

// ExtensionsChangedMsg 는 확장 라이프사이클 상태 변경 시 대시보드 WS 로 푸시하는 페이로드(type 디스크리미네이터 flat JSON).
// Supervisor 가 확장명만 발행 → Gateway 가 sys:extensions[name] 1-hop 직독해 스냅샷을 동봉(대시보드 라운드트립 불요).
type ExtensionsChangedMsg struct {
	Type      string          `json:"type"`                // "extensions_changed"
	Name      string          `json:"name"`                // 변경된 확장명
	Removed   bool            `json:"removed,omitempty"`   // sys:extensions 에서 사라짐(Remove)
	Extension json.RawMessage `json:"extension,omitempty"` // 현재 스냅샷(catalog/desired/actual/status/config_version)
}

// startExtStateChangedConsumer 는 relay 가 발행하는 확장 이벤트 채널(event:ext:{name}:{type})을
// PSUBSCRIBE 로 통째 구독해, 확장명만 담은 signal-only WS `ext_state_changed` 를 전 대시보드에
// 팬아웃한다(D32 — frontend.md §11-5-ui). 페이로드 무파싱(확장 events[] "구독만·무파싱" 정합) —
// 수신 클라가 GET /api/extensions/{name}/ui 를 refetch 한다(rules_updated→automation_rules_changed 동형).
// go-redis PubSub 은 reconnect 시 자동 재구독(X2 별도 처리 불요).
func startExtStateChangedConsumer(ctx context.Context) {
	go func() {
		sub := GlobalRedis.client.PSubscribe(ctx, extEventPattern)
		defer sub.Close()
		ch := sub.Channel()
		const prefix = "omnihub:event:ext:"
		for {
			select {
			case <-ctx.Done():
				return
			case msg, ok := <-ch:
				if !ok {
					return
				}
				// 채널 = omnihub:event:ext:{name}:{type} → name 추출({name}·{type} 모두 [a-z0-9_], 콜론 불포함)
				rest := strings.TrimPrefix(msg.Channel, prefix)
				name, _, found := strings.Cut(rest, ":")
				if !found || name == "" {
					continue
				}
				b, _ := json.Marshal(map[string]string{"type": "ext_state_changed", "name": name})
				broadcastToAll(b)
			}
		}
	}()
}

// startExtensionsChangedConsumer 는 event:sys:extensions_changed(Supervisor 발행)를 구독해
// 변경된 확장의 sys:extensions 스냅샷을 전 WS 클라이언트에 푸시한다(대시보드 실시간 — extension-lifecycle §8.4).
// go-redis PubSub 은 reconnect 시 자동 재구독하므로 X2 별도 처리 불요.
func startExtensionsChangedConsumer(ctx context.Context) {
	go func() {
		sub := GlobalRedis.client.Subscribe(ctx, extChangedChannel)
		defer sub.Close()
		ch := sub.Channel()
		for {
			select {
			case <-ctx.Done():
				return
			case msg, ok := <-ch:
				if !ok {
					return
				}
				name := msg.Payload // Supervisor 는 확장명(문자열)만 발행
				out := ExtensionsChangedMsg{Type: "extensions_changed", Name: name}
				cctx, ccancel := context.WithTimeout(ctx, 2*time.Second)
				snap, err := GlobalRedis.client.HGet(cctx, sysExtensionsKey, name).Result()
				ccancel()
				switch {
				case err == redis.Nil:
					out.Removed = true // Remove → 필드 삭제됨(스냅샷 없음)
				case err != nil:
					log.Warn("HGET sys:extensions failed during extensions_changed push", "name", name, "err", err)
					continue
				default:
					out.Extension = json.RawMessage(snap)
				}
				b, _ := json.Marshal(out)
				broadcastToAll(b)
			}
		}
	}()
}
