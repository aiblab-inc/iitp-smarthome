package main

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"os"

	"google.golang.org/grpc"

	pbGateway "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/gateway"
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
	socketPath := GlobalConfig.GatewaySocket
	log.Info("Starting Gateway gRPC server over UDS", "socket", socketPath)

	// Clean up pre-existing socket file if it exists to avoid address-in-use errors
	if _, err := os.Stat(socketPath); err == nil {
		log.Info("Removing stale Gateway gRPC UDS socket file")
		_ = os.Remove(socketPath)
	}

	lis, err := net.Listen("unix", socketPath)
	if err != nil {
		return nil, fmt.Errorf("failed to listen on UDS socket %s: %w", socketPath, err)
	}

	// Apply OS Unix file security group & permission constraints (D9 / chmod 770)
	if err := os.Chmod(socketPath, 0770); err != nil {
		log.Warn("Failed to set UDS socket permissions (0770)", "socket", socketPath, "err", err)
	}

	grpcServer := grpc.NewServer()
	pbGateway.RegisterGatewayServiceServer(grpcServer, NewGatewayGRPCServer(db))

	go func() {
		log.Info("Gateway gRPC server is listening", "socket", socketPath)
		if err := grpcServer.Serve(lis); err != nil {
			log.Error("Gateway gRPC server stopped serving", "err", err)
		}
	}()

	// Monitor context cancellation to gracefully shutdown the server
	go func() {
		<-ctx.Done()
		log.Info("Stopping Gateway gRPC server gracefully")
		grpcServer.GracefulStop()
		_ = os.Remove(socketPath)
	}()

	return grpcServer, nil
}
