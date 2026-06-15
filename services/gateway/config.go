package main

import (
	"os"
	"path/filepath"
	"strings"
)

// Config holds all configurations for the Gateway service
type Config struct {
	Port        string
	MockAuth    bool
	DBPath      string
	RedisSocket string
	// gRPC 엔드포인트 target 문자열. "unix:/path"=UDS, "host:port"=TCP.
	// 미설정 시 runtimeDir 하위 UDS 소켓을 기본값으로 사용한다.
	GatewayGRPC string // 본 서비스가 listen 하는 주소
	AgentGRPC   string // Agent 서비스 dial 주소
	MatterGRPC  string // Matter 서비스 dial 주소
}

// GlobalConfig is the global configuration instance
var GlobalConfig *Config

// LoadConfig initializes configurations with environment variables and intelligent directory fallbacks
func LoadConfig() {
	port := os.Getenv("PORT")
	if port == "" {
		// dev 기본 8081 — 비컨테이너 동일호스트에서 Tyk 8080과 분리(G8).
		// 컨테이너는 PORT=8080 명시(Tyk→gateway:8080 타깃 정합).
		port = "8081"
	}

	mockAuthEnv := os.Getenv("MOCK_AUTH")
	// MOCK_AUTH must be explicitly set to "true" — unset defaults to false (secure)
	mockAuth := strings.ToLower(mockAuthEnv) == "true"

	// Systemd runtime directory is usually /var/run/omnihub
	// In local dev without root privilege, we gracefully fallback to /tmp/omnihub
	runtimeDir := "/var/run/omnihub"
	if err := checkDirWritable(runtimeDir); err != nil {
		runtimeDir = "/tmp/omnihub"
		_ = os.MkdirAll(runtimeDir, 0775)
	}

	dbPath := os.Getenv("DB_PATH")
	if dbPath == "" {
		dbPath = filepath.Join(runtimeDir, "gateway.db")
	}

	redisSocket := os.Getenv("REDIS_SOCKET")
	if redisSocket == "" {
		redisSocket = filepath.Join(runtimeDir, "redis.sock")
	}

	// gRPC 엔드포인트: OMNIHUB_*_GRPC 미설정 시 runtimeDir UDS 소켓을 기본값으로 한다.
	gatewayGRPC := os.Getenv("OMNIHUB_GATEWAY_GRPC")
	if gatewayGRPC == "" {
		gatewayGRPC = "unix:" + filepath.Join(runtimeDir, "gateway-grpc.sock")
	}

	agentGRPC := os.Getenv("OMNIHUB_AGENT_GRPC")
	if agentGRPC == "" {
		agentGRPC = "unix:" + filepath.Join(runtimeDir, "agent-grpc.sock")
	}

	matterGRPC := os.Getenv("OMNIHUB_MATTER_GRPC")
	if matterGRPC == "" {
		matterGRPC = "unix:" + filepath.Join(runtimeDir, "matter-grpc.sock")
	}

	GlobalConfig = &Config{
		Port:        port,
		MockAuth:    mockAuth,
		DBPath:      dbPath,
		RedisSocket: redisSocket,
		GatewayGRPC: gatewayGRPC,
		AgentGRPC:   agentGRPC,
		MatterGRPC:  matterGRPC,
	}

	log.Info("Configurations loaded",
		"port", GlobalConfig.Port,
		"mock_auth", GlobalConfig.MockAuth,
		"db_path", GlobalConfig.DBPath,
		"redis_socket", GlobalConfig.RedisSocket,
		"gateway_grpc", GlobalConfig.GatewayGRPC,
		"agent_grpc", GlobalConfig.AgentGRPC,
		"matter_grpc", GlobalConfig.MatterGRPC,
	)
}

// checkDirWritable checks if a directory exists and is writable, otherwise returns an error
func checkDirWritable(path string) error {
	// If path doesn't exist, try to create it
	if _, err := os.Stat(path); os.IsNotExist(err) {
		if err := os.MkdirAll(path, 0775); err != nil {
			return err
		}
	}

	// Try creating a temporary dummy file to verify write permission
	dummyFile := filepath.Join(path, ".omnihub_write_test")
	file, err := os.OpenFile(dummyFile, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0666)
	if err != nil {
		return err
	}
	file.Close()
	_ = os.Remove(dummyFile)

	return nil
}
