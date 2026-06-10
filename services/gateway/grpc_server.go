package main

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"os"

	"google.golang.org/grpc"

	pbGateway "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/gateway"
	"github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/shared-go/transport"
)

type GatewayGRPCServer struct {
	pbGateway.UnimplementedGatewayServiceServer
	db *sql.DB
}

// NewGatewayGRPCServer creates a new instance of GatewayGRPCServer
func NewGatewayGRPCServer(db *sql.DB) *GatewayGRPCServer {
	return &GatewayGRPCServer{db: db}
}

// GetHomeProfile handles Agent's self-healing synchronization requests
func (s *GatewayGRPCServer) GetHomeProfile(ctx context.Context, req *pbGateway.GetHomeProfileRequest) (*pbGateway.HomeProfileResponse, error) {
	log.Info("gRPC GetHomeProfile called by downstream service")
	
	snapshot, err := GetHomeProfileSnapshot(ctx, s.db)
	if err != nil {
		log.Error("gRPC GetHomeProfile snapshot query failed", "err", err)
		return nil, fmt.Errorf("failed to retrieve home profile snapshot: %w", err)
	}

	return snapshot, nil
}

// AssignDevice handles mapping of labels and spaces to unregistered/unassigned devices
func (s *GatewayGRPCServer) AssignDevice(ctx context.Context, req *pbGateway.AssignDeviceRequest) (*pbGateway.AssignDeviceResponse, error) {
	log.Info("gRPC AssignDevice called", 
		"node_id", req.NodeId, 
		"ep", req.Ep, 
		"label", req.Label, 
		"space_id", req.SpaceId,
	)

	err := AssignDeviceTx(ctx, s.db, req.NodeId, req.Ep, req.Label, req.SpaceId)
	if err != nil {
		log.Error("gRPC AssignDevice Tx failed", "node_id", req.NodeId, "err", err)
		return &pbGateway.AssignDeviceResponse{
			Ok:    false,
			Error: fmt.Sprintf("AssignDevice transaction failed: %v", err),
		}, nil
	}

	return &pbGateway.AssignDeviceResponse{Ok: true}, nil
}

// StartGRPCServer initializes and runs the Gateway gRPC UDS server
func StartGRPCServer(ctx context.Context, db *sql.DB) (*grpc.Server, error) {
	ep := transport.Resolve(GlobalConfig.GatewayGRPC)
	network, address := ep.Listen()
	log.Info("Starting Gateway gRPC server", "network", network, "address", address)

	// UDS 모드에서만 잔존 소켓 파일 정리 (TCP는 해당 없음)
	if ep.UDS {
		if _, err := os.Stat(address); err == nil {
			log.Info("Removing stale Gateway gRPC UDS socket file")
			_ = os.Remove(address)
		}
	}

	lis, err := net.Listen(network, address)
	if err != nil {
		return nil, fmt.Errorf("failed to listen on %s %s: %w", network, address, err)
	}

	// UDS 모드에서만 Unix 파일 권한 적용 (D9 / chmod 770)
	if ep.UDS {
		if err := os.Chmod(address, 0770); err != nil {
			log.Warn("Failed to set UDS socket permissions (0770)", "socket", address, "err", err)
		}
	}

	grpcServer := grpc.NewServer()
	pbGateway.RegisterGatewayServiceServer(grpcServer, NewGatewayGRPCServer(db))

	go func() {
		log.Info("Gateway gRPC server is listening", "network", network, "address", address)
		if err := grpcServer.Serve(lis); err != nil {
			log.Error("Gateway gRPC server stopped serving", "err", err)
		}
	}()

	// Monitor context cancellation to gracefully shutdown the server
	go func() {
		<-ctx.Done()
		log.Info("Stopping Gateway gRPC server gracefully")
		grpcServer.GracefulStop()
		if ep.UDS {
			_ = os.Remove(address)
		}
	}()

	return grpcServer, nil
}
