package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pbSupervisor "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/supervisor"
)

// 확장 라이프사이클 라우트(svc-gateway §102-107) — Gateway 는 웹 엣지·relay(확장 입력 미소유):
// 표시는 sys:extensions 1-hop 직독, 변경은 Supervisor narrow gRPC 중개. 인가=거주자(remove만 critical).
const sysExtensionsKey = "omnihub:sys:extensions"

const extGRPCTimeout = 10 * time.Second

// handleExtensions — GET /api/extensions: 라이프사이클 상태 목록(HGETALL sys:extensions 1-hop).
func (s *GatewayServer) handleExtensions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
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

// handleExtensionItem — /api/extensions/{name}[/config|/enable|/disable]:
//   GET {name}            → Supervisor.GetConfig (resident)
//   PUT {name}/config     → Supervisor.Provision (resident, env 전체 셋)
//   POST {name}/enable    → Supervisor.Enable (resident)
//   POST {name}/disable   → Supervisor.Disable (resident)
//   DELETE {name}         → Supervisor.Remove (critical — deprovision)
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
	jsonResponse(w, http.StatusOK, map[string]any{
		"name":           name,
		"catalog":        resp.GetCatalog().AsMap(),
		"env_values":     resp.GetEnvValues(),
		"state":          strings.ToLower(resp.GetState().String()),
		"config_version": resp.GetConfigVersion(),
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
