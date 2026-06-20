package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/structpb"

	pb "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/supervisor"
)

// supervisorServer — SupervisorService gRPC 어댑터(얇은 변환·에러 매핑). 비즈니스 로직은 Manager.
// 인증 없음(코어-코어 네트워크 격리 단독, option 2). UnimplementedSupervisorServiceServer 임베드 —
// Enable/Disable/Remove 는 step④에서 구현(현재 Unimplemented 상속).
type supervisorServer struct {
	pb.UnimplementedSupervisorServiceServer
	mgr *Manager
	log *slog.Logger
}

func newSupervisorServer(mgr *Manager, log *slog.Logger) *supervisorServer {
	return &supervisorServer{mgr: mgr, log: log}
}

func (s *supervisorServer) AddCatalogEntry(ctx context.Context, req *pb.AddCatalogEntryRequest) (*emptypb.Empty, error) {
	if err := s.mgr.AddCatalogEntry(req.GetEntry()); err != nil {
		return nil, mapErr(err)
	}
	return &emptypb.Empty{}, nil
}

func (s *supervisorServer) Provision(ctx context.Context, req *pb.ProvisionRequest) (*pb.ProvisionResponse, error) {
	res, err := s.mgr.Provision(req.GetName(), req.GetEnv())
	if err != nil {
		return nil, mapErr(err)
	}
	return &pb.ProvisionResponse{
		State:         stateToEnum(res.State),
		ConfigVersion: res.ConfigVersion,
		ValidationMsg: res.Msg,
	}, nil
}

func (s *supervisorServer) GetConfig(ctx context.Context, req *pb.NameRequest) (*pb.GetConfigResponse, error) {
	ext, err := s.mgr.GetConfig(req.GetName())
	if err != nil {
		return nil, mapErr(err)
	}
	catalog, err := catalogToStruct(ext)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "build catalog struct: %v", err)
	}
	envValues := map[string]string{}
	if ext.EnvJSON != "" {
		_ = json.Unmarshal([]byte(ext.EnvJSON), &envValues)
	}
	return &pb.GetConfigResponse{
		Catalog:       catalog,
		EnvValues:     envValues,
		State:         stateToEnum(ext.State),
		ConfigVersion: ext.ConfigVersion,
	}, nil
}

func (s *supervisorServer) Enable(ctx context.Context, req *pb.NameRequest) (*emptypb.Empty, error) {
	if err := s.mgr.Enable(req.GetName()); err != nil {
		return nil, mapErr(err)
	}
	return &emptypb.Empty{}, nil
}

func (s *supervisorServer) Disable(ctx context.Context, req *pb.NameRequest) (*emptypb.Empty, error) {
	if err := s.mgr.Disable(req.GetName()); err != nil {
		return nil, mapErr(err)
	}
	return &emptypb.Empty{}, nil
}

func (s *supervisorServer) Remove(ctx context.Context, req *pb.NameRequest) (*emptypb.Empty, error) {
	if err := s.mgr.Remove(req.GetName()); err != nil {
		return nil, mapErr(err)
	}
	return &emptypb.Empty{}, nil
}

// mapErr 은 Manager 에러를 gRPC status code 로 매핑한다(supervisor.proto 에러 모델).
func mapErr(err error) error {
	var se *StructError
	switch {
	case errors.As(err, &se):
		return status.Error(codes.InvalidArgument, se.Msg)
	case errors.Is(err, ErrNotFound):
		return status.Error(codes.NotFound, err.Error())
	case errors.Is(err, ErrAlreadyExists):
		return status.Error(codes.AlreadyExists, err.Error())
	case errors.Is(err, ErrFailedPrecondition):
		return status.Error(codes.FailedPrecondition, err.Error())
	default:
		return status.Error(codes.Internal, err.Error())
	}
}

// stateToEnum 은 저장 state 문자열을 proto ExtensionState 로 매핑한다.
func stateToEnum(state string) pb.ExtensionState {
	switch state {
	case "cataloged":
		return pb.ExtensionState_CATALOGED
	case "provisioned":
		return pb.ExtensionState_PROVISIONED
	case "validated":
		return pb.ExtensionState_VALIDATED
	case "validation_failed":
		return pb.ExtensionState_VALIDATION_FAILED
	case "enabled":
		return pb.ExtensionState_ENABLED
	case "running":
		return pb.ExtensionState_RUNNING
	case "disabled":
		return pb.ExtensionState_DISABLED
	case "failed":
		return pb.ExtensionState_FAILED
	default:
		return pb.ExtensionState_EXTENSION_STATE_UNSPECIFIED
	}
}

// catalogToStruct 는 Extension 의 카탈로그 필드를 GetConfigResponse.catalog Struct 로 만든다
// (manifest 제외 — prefill 불요, §GetConfigResponse). JSON 문자열 필드는 객체로 복원해 싣는다.
func catalogToStruct(ext *Extension) (*structpb.Struct, error) {
	m := map[string]any{
		"version":     ext.Version,
		"image_url":   ext.ImageURL,
		"description": ext.Description,
	}
	for key, raw := range map[string]string{
		"env_schema":      ext.EnvSchema,
		"volume_spec":     ext.VolumeSpec,
		"resource_limits": ext.ResourceLimits,
	} {
		if raw == "" {
			continue
		}
		var obj any
		if err := json.Unmarshal([]byte(raw), &obj); err != nil {
			return nil, err
		}
		m[key] = obj
	}
	return structpb.NewStruct(m)
}
