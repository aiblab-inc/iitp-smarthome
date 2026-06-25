package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
	provisionEnv                        map[string]string
	getConfigResp                       *pbSupervisor.GetConfigResponse
	provisionResp                       *pbSupervisor.ProvisionResponse
	containerStatusResp                 *pbSupervisor.GetContainerStatusResponse
	err                                 error
}

func (f *fakeSupervisorClient) AddCatalogEntry(_ context.Context, _ *pbSupervisor.AddCatalogEntryRequest, _ ...grpc.CallOption) (*emptypb.Empty, error) {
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
