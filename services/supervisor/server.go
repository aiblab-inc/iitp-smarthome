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
		ManifestJson:  ext.Manifest, // 정적 manifest passthrough(빈 문자열=미설정 — admin 비-게이팅 표시용)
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

// GetContainerStatus 는 전 스택 컨테이너 재시작 텔레메트리를 가공 없이 매핑해 반환한다(D12 §3, read-only).
//
//	배지(thrashing) 판정은 소비자(Gateway/admin)가 state="restarting" 등으로 수행 — 여기선 원시값만.
func (s *supervisorServer) GetContainerStatus(ctx context.Context, _ *emptypb.Empty) (*pb.GetContainerStatusResponse, error) {
	infos, err := s.mgr.ContainerStatus(ctx)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "container status: %v", err)
	}
	out := make([]*pb.ContainerStatus, 0, len(infos))
	for _, in := range infos {
		out = append(out, &pb.ContainerStatus{
			Name:         in.Name,
			RestartCount: in.RestartCount,
			LastExitCode: in.LastExitCode,
			LastFailedAt: in.LastFailedAt,
			State:        in.State,
		})
	}
	return &pb.GetContainerStatusResponse{Containers: out}, nil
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
// (manifest 제외 — prefill 불요, §GetConfigResponse). catalogMap 과 동일 비밀-제외 필드 집합.
func catalogToStruct(ext *Extension) (*structpb.Struct, error) {
	return structpb.NewStruct(catalogMap(ext))
}
