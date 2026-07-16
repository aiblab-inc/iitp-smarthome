package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/structpb"

	pbSupervisor "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/supervisor"
)

// fakeSupervisorClient — pbSupervisor.SupervisorServiceClient 스텁(설정 가능 응답/에러).
type fakeSupervisorClient struct {
	lastEnable, lastDisable, lastRemove string
	lastAddEntry                        *structpb.Struct
	provisionEnv                        map[string]string
	getConfigResp                       *pbSupervisor.GetConfigResponse
	provisionResp                       *pbSupervisor.ProvisionResponse
	containerStatusResp                 *pbSupervisor.GetContainerStatusResponse
	err                                 error
}

func (f *fakeSupervisorClient) AddCatalogEntry(_ context.Context, in *pbSupervisor.AddCatalogEntryRequest, _ ...grpc.CallOption) (*emptypb.Empty, error) {
	f.lastAddEntry = in.GetEntry()
	return &emptypb.Empty{}, f.err
}
func (f *fakeSupervisorClient) Provision(_ context.Context, in *pbSupervisor.ProvisionRequest, _ ...grpc.CallOption) (*pbSupervisor.ProvisionResponse, error) {
	f.provisionEnv = in.GetEnv()
	if f.err != nil {
		return nil, f.err
	}
	return f.provisionResp, nil
}
func (f *fakeSupervisorClient) Enable(_ context.Context, in *pbSupervisor.NameRequest, _ ...grpc.CallOption) (*emptypb.Empty, error) {
	f.lastEnable = in.GetName()
	return &emptypb.Empty{}, f.err
}
func (f *fakeSupervisorClient) Disable(_ context.Context, in *pbSupervisor.NameRequest, _ ...grpc.CallOption) (*emptypb.Empty, error) {
	f.lastDisable = in.GetName()
	return &emptypb.Empty{}, f.err
}
func (f *fakeSupervisorClient) Remove(_ context.Context, in *pbSupervisor.NameRequest, _ ...grpc.CallOption) (*emptypb.Empty, error) {
	f.lastRemove = in.GetName()
	return &emptypb.Empty{}, f.err
}
func (f *fakeSupervisorClient) GetConfig(_ context.Context, _ *pbSupervisor.NameRequest, _ ...grpc.CallOption) (*pbSupervisor.GetConfigResponse, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.getConfigResp, nil
}
func (f *fakeSupervisorClient) GetContainerStatus(_ context.Context, _ *emptypb.Empty, _ ...grpc.CallOption) (*pbSupervisor.GetContainerStatusResponse, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.containerStatusResp, nil
}

func extTestServer(fake *fakeSupervisorClient) *GatewayServer {
	GlobalConfig = &Config{}
	return &GatewayServer{supervisorClient: fake}
}

// extAuthed sets Tyk-injected identity headers carrying resident+critical scope so
// authorize()-gated routes (remove=critical) pass in unit tests (실 인증 경로).
func extAuthed(req *http.Request) *http.Request {
	req.Header.Set("X-User-Id", "u-1")
	req.Header.Set("X-User-Scopes", tykScopes("omnihub:resident", "omnihub:critical"))
	return req
}

func TestExtItemRouting(t *testing.T) {
	cat, _ := structpb.NewStruct(map[string]any{"version": "1.0.0"})
	fake := &fakeSupervisorClient{
		getConfigResp: &pbSupervisor.GetConfigResponse{Catalog: cat, State: pbSupervisor.ExtensionState_RUNNING, ConfigVersion: 2},
		provisionResp: &pbSupervisor.ProvisionResponse{State: pbSupervisor.ExtensionState_VALIDATED, ConfigVersion: 1},
	}
	s := extTestServer(fake)

	cases := []struct {
		method, path, body string
		want               int
	}{
		{http.MethodGet, "/api/extensions/kma", "", http.StatusOK},
		{http.MethodPut, "/api/extensions/kma/config", `{"env":{"K":"v"}}`, http.StatusOK},
		{http.MethodPost, "/api/extensions/kma/enable", "", http.StatusAccepted},
		{http.MethodPost, "/api/extensions/kma/disable", "", http.StatusAccepted},
		{http.MethodDelete, "/api/extensions/kma", "", http.StatusOK},
		{http.MethodGet, "/api/extensions/", "", http.StatusBadRequest},          // name 없음
		{http.MethodPost, "/api/extensions/kma/config", "", http.StatusNotFound}, // config 는 PUT 만
		{http.MethodGet, "/api/extensions/kma/bogus", "", http.StatusNotFound},
	}
	for _, c := range cases {
		req := extAuthed(httptest.NewRequest(c.method, c.path, strings.NewReader(c.body)))
		rec := httptest.NewRecorder()
		s.handleExtensionItem(rec, req)
		if rec.Code != c.want {
			t.Errorf("%s %s → %d, want %d", c.method, c.path, rec.Code, c.want)
		}
	}
}

func TestExtEnableDisableRoutesToCorrectRPC(t *testing.T) {
	fake := &fakeSupervisorClient{}
	s := extTestServer(fake)

	s.handleExtensionItem(httptest.NewRecorder(), extAuthed(httptest.NewRequest(http.MethodPost, "/api/extensions/kma/enable", nil)))
	if fake.lastEnable != "kma" {
		t.Fatalf("Enable name = %q, want kma", fake.lastEnable)
	}
	s.handleExtensionItem(httptest.NewRecorder(), extAuthed(httptest.NewRequest(http.MethodPost, "/api/extensions/door/disable", nil)))
	if fake.lastDisable != "door" {
		t.Fatalf("Disable name = %q, want door", fake.lastDisable)
	}
}

func TestExtProvisionPassesEnvAndValidationMsg(t *testing.T) {
	fake := &fakeSupervisorClient{
		provisionResp: &pbSupervisor.ProvisionResponse{
			State: pbSupervisor.ExtensionState_VALIDATION_FAILED, ConfigVersion: 3, ValidationMsg: "API_KEY: required",
		},
	}
	s := extTestServer(fake)
	req := extAuthed(httptest.NewRequest(http.MethodPut, "/api/extensions/kma/config", strings.NewReader(`{"env":{"API_KEY":"x"}}`)))
	rec := httptest.NewRecorder()
	s.handleExtensionItem(rec, req)

	if fake.provisionEnv["API_KEY"] != "x" {
		t.Fatalf("env not passed through: %v", fake.provisionEnv)
	}
	var resp map[string]any
	json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp["state"] != "validation_failed" || resp["validation_msg"] != "API_KEY: required" {
		t.Fatalf("validation passthrough wrong: %+v", resp)
	}
}

// B1: GetConfig 가 동봉한 manifest_json 을 GET {name} 응답에 manifest(raw JSON)로 패스하고,
// 빈 문자열이면 필드를 생략하는지 검증(admin 비-게이팅 표시 데이터 출처, §11-5).
func TestExtGetConfigManifestPassthrough(t *testing.T) {
	cat, _ := structpb.NewStruct(map[string]any{"version": "1.0.0"})
	mani := `{"tools":[],"events":[{"type":"current_updated"}]}`
	fake := &fakeSupervisorClient{
		getConfigResp: &pbSupervisor.GetConfigResponse{Catalog: cat, State: pbSupervisor.ExtensionState_RUNNING, ConfigVersion: 2, ManifestJson: mani},
	}
	s := extTestServer(fake)
	rec := httptest.NewRecorder()
	s.handleExtensionItem(rec, extAuthed(httptest.NewRequest(http.MethodGet, "/api/extensions/kma", nil)))
	var resp map[string]any
	json.Unmarshal(rec.Body.Bytes(), &resp)
	m, ok := resp["manifest"].(map[string]any)
	if !ok {
		t.Fatalf("manifest not passed through: %+v", resp["manifest"])
	}
	evs, _ := m["events"].([]any)
	if len(evs) != 1 {
		t.Fatalf("manifest events not preserved: %+v", m["events"])
	}

	// 빈 manifest → 필드 생략(RPC 실패 아님).
	fake.getConfigResp.ManifestJson = ""
	rec2 := httptest.NewRecorder()
	s.handleExtensionItem(rec2, extAuthed(httptest.NewRequest(http.MethodGet, "/api/extensions/kma", nil)))
	var resp2 map[string]any
	json.Unmarshal(rec2.Body.Bytes(), &resp2)
	if _, present := resp2["manifest"]; present {
		t.Fatalf("empty manifest should be omitted, got: %+v", resp2["manifest"])
	}
}

// POST /api/extensions — 수동 카탈로그 엔트리 추가(pass-through→AddCatalogEntry). 정상 201·entry 전달,
// invalid JSON→400(supervisor 미호출), 중복명(AlreadyExists)→409.
func TestExtAddCatalogPassthrough(t *testing.T) {
	fake := &fakeSupervisorClient{}
	s := extTestServer(fake)

	// 정상: entry 객체가 Struct 로 supervisor 에 전달되고 201.
	body := `{"name":"kma","version":"1.0.0","image_url":"omnihub-ext-kma:dev"}`
	rec := httptest.NewRecorder()
	s.handleExtensions(rec, extAuthed(httptest.NewRequest(http.MethodPost, "/api/extensions", strings.NewReader(body))))
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST valid → %d, want 201", rec.Code)
	}
	if fake.lastAddEntry == nil || fake.lastAddEntry.GetFields()["name"].GetStringValue() != "kma" {
		t.Fatalf("entry not passed through: %+v", fake.lastAddEntry)
	}

	// invalid JSON → 400, supervisor 미호출.
	fake.lastAddEntry = nil
	rec2 := httptest.NewRecorder()
	s.handleExtensions(rec2, extAuthed(httptest.NewRequest(http.MethodPost, "/api/extensions", strings.NewReader(`{bad`))))
	if rec2.Code != http.StatusBadRequest {
		t.Fatalf("POST invalid JSON → %d, want 400", rec2.Code)
	}
	if fake.lastAddEntry != nil {
		t.Fatalf("supervisor should not be called on invalid JSON")
	}

	// 중복명(AlreadyExists) → 409.
	fake.err = status.Error(codes.AlreadyExists, "kma")
	rec3 := httptest.NewRecorder()
	s.handleExtensions(rec3, extAuthed(httptest.NewRequest(http.MethodPost, "/api/extensions", strings.NewReader(body))))
	if rec3.Code != http.StatusConflict {
		t.Fatalf("POST duplicate → %d, want 409", rec3.Code)
	}

	// critical 결여(resident 만) → 403 + WWW-Authenticate 챌린지(전역 인터셉터 승격 유도). supervisor 미호출.
	fake.err = nil
	fake.lastAddEntry = nil
	recNoCrit := httptest.NewRecorder()
	reqNoCrit := httptest.NewRequest(http.MethodPost, "/api/extensions", strings.NewReader(body))
	reqNoCrit.Header.Set("X-User-Id", "u-2")
	reqNoCrit.Header.Set("X-User-Scopes", tykScopes("omnihub:resident"))
	s.handleExtensions(recNoCrit, reqNoCrit)
	if recNoCrit.Code != http.StatusForbidden {
		t.Fatalf("POST without critical → %d, want 403", recNoCrit.Code)
	}
	if !strings.Contains(recNoCrit.Header().Get("WWW-Authenticate"), "omnihub:critical") {
		t.Fatalf("missing critical step-up challenge: %q", recNoCrit.Header().Get("WWW-Authenticate"))
	}
	if fake.lastAddEntry != nil {
		t.Fatalf("supervisor must not be called without critical scope")
	}
}

func TestExtGRPCErrorMapping(t *testing.T) {
	cases := []struct {
		code codes.Code
		want int
	}{
		{codes.NotFound, http.StatusNotFound},
		{codes.AlreadyExists, http.StatusConflict},
		{codes.InvalidArgument, http.StatusBadRequest},
		{codes.FailedPrecondition, http.StatusConflict},
		{codes.Unavailable, http.StatusServiceUnavailable},
		{codes.Internal, http.StatusInternalServerError},
	}
	for _, c := range cases {
		fake := &fakeSupervisorClient{err: status.Error(c.code, "x")}
		s := extTestServer(fake)
		rec := httptest.NewRecorder()
		s.handleExtensionItem(rec, extAuthed(httptest.NewRequest(http.MethodGet, "/api/extensions/kma", nil)))
		if rec.Code != c.want {
			t.Errorf("code %v → HTTP %d, want %d", c.code, rec.Code, c.want)
		}
	}
}

func TestExtRemoveRequiresCritical(t *testing.T) {
	// critical scope 보유 세션 → 통과(거부 경로는 authorize 단위검증). 여기선 critical 경로가 Remove 로 라우팅되는지.
	fake := &fakeSupervisorClient{}
	s := extTestServer(fake)
	rec := httptest.NewRecorder()
	s.handleExtensionItem(rec, extAuthed(httptest.NewRequest(http.MethodDelete, "/api/extensions/kma", nil)))
	if rec.Code != http.StatusOK || fake.lastRemove != "kma" {
		t.Fatalf("DELETE → code=%d remove=%q", rec.Code, fake.lastRemove)
	}
}

// extUI(D32) — GET /api/extensions/{name}/ui: sys:services manifest ui 블록 + ui 참조 슬롯 HGETALL
// 1-hop 단일 fetch. Supervisor gRPC 미경유(fake 무호출)·env 비노출.
func TestExtUI(t *testing.T) {
	mr, err := miniredis.Run()
	if err != nil {
		t.Fatalf("miniredis: %v", err)
	}
	defer mr.Close()
	GlobalRedis = &RedisService{client: redis.NewClient(&redis.Options{Addr: mr.Addr()})}
	s := extTestServer(&fakeSupervisorClient{err: status.Error(codes.Internal, "must not be called")})

	// running 확장 manifest(ui 선언, page 가 current·forecast 두 슬롯 참조) — Supervisor RegisterService 형상
	manifest := `{"name":"kma","ui":{"title":{"ko":"날씨"},"home_widget":{"widget":"stat","slot":"current","fields":[{"key":"temp","unit":"°C"}]},"page":[{"widget":"stat","slot":"current"},{"widget":"text","slot":"forecast","template":"1시간 후 {temp_1h}°C"}]},"context_contributions":[]}`
	mr.HSet("omnihub:sys:services", "kma", manifest)
	// 슬롯 Hash = JSON_PER_FIELD(relay PublishState 형상). forecast 는 미발행(빈 객체 기대).
	mr.HSet("omnihub:state:ext:kma:current", "temp", "23.5", "pty_condition", `"맑음"`)

	rec := httptest.NewRecorder()
	s.handleExtensionItem(rec, extAuthed(httptest.NewRequest(http.MethodGet, "/api/extensions/kma/ui", nil)))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET ui → %d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		Name  string                                `json:"name"`
		UI    map[string]any                        `json:"ui"`
		Slots map[string]map[string]json.RawMessage `json:"slots"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("response parse: %v", err)
	}
	if out.Name != "kma" || out.UI["title"] == nil {
		t.Fatalf("ui passthrough missing: %+v", out.UI)
	}
	if string(out.Slots["current"]["temp"]) != "23.5" || string(out.Slots["current"]["pty_condition"]) != `"맑음"` {
		t.Fatalf("slot fields wrong: %+v", out.Slots["current"])
	}
	if fc, ok := out.Slots["forecast"]; !ok || len(fc) != 0 {
		t.Fatalf("unpublished slot must be empty object, got %+v", out.Slots)
	}

	// ui 미선언 확장 → 404
	mr.HSet("omnihub:sys:services", "plain", `{"name":"plain","tools":[]}`)
	rec = httptest.NewRecorder()
	s.handleExtensionItem(rec, extAuthed(httptest.NewRequest(http.MethodGet, "/api/extensions/plain/ui", nil)))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("no-ui extension → %d, want 404", rec.Code)
	}

	// 미등록(미실행) 확장 → 404
	rec = httptest.NewRecorder()
	s.handleExtensionItem(rec, extAuthed(httptest.NewRequest(http.MethodGet, "/api/extensions/ghost/ui", nil)))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("not-running extension → %d, want 404", rec.Code)
	}
}
