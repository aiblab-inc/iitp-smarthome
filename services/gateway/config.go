package main

import (
	"os"
	"path/filepath"
	"strings"
)

// Config holds all configurations for the Gateway service
type Config struct {
	Port           string
	MockAuth       bool
	DBPath         string
	RedisSocket    string
	GatewaySocket  string
	AgentSocket    string
	MatterSocket   string
}

// GlobalConfig is the global configuration instance
var GlobalConfig *Config

// LoadConfig initializes configurations with environment variables and intelligent directory fallbacks
func LoadConfig() {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	mockAuthEnv := os.Getenv("MOCK_AUTH")
	// Default mockAuth to true if not explicitly set, or if set to "true"
	mockAuth := strings.ToLower(mockAuthEnv) == "true" || mockAuthEnv == ""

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

	gatewaySocket := os.Getenv("GATEWAY_SOCKET")
	if gatewaySocket == "" {
		gatewaySocket = filepath.Join(runtimeDir, "gateway-grpc.sock")
	}

	agentSocket := os.Getenv("AGENT_SOCKET")
	if agentSocket == "" {
		agentSocket = filepath.Join(runtimeDir, "agent-grpc.sock")
	}

	matterSocket := os.Getenv("MATTER_SOCKET")
	if matterSocket == "" {
		matterSocket = filepath.Join(runtimeDir, "matter-grpc.sock")
	}

	GlobalConfig = &Config{
		Port:          port,
		MockAuth:      mockAuth,
		DBPath:        dbPath,
		RedisSocket:   redisSocket,
		GatewaySocket: gatewaySocket,
		AgentSocket:   agentSocket,
		MatterSocket:  matterSocket,
	}

	log.Info("Configurations loaded",
		"port", GlobalConfig.Port,
		"mock_auth", GlobalConfig.MockAuth,
		"db_path", GlobalConfig.DBPath,
		"redis_socket", GlobalConfig.RedisSocket,
		"gateway_socket", GlobalConfig.GatewaySocket,
		"agent_socket", GlobalConfig.AgentSocket,
		"matter_socket", GlobalConfig.MatterSocket,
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
