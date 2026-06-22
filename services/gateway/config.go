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
	GatewayGRPC    string // 본 서비스가 listen 하는 주소
	AgentGRPC      string // Agent 서비스 dial 주소
	MatterGRPC     string // Matter 서비스 dial 주소
	SupervisorGRPC string // Supervisor dial 주소(확장 제어 평면 — 네트워크 격리 단독, option 2)
	// WallpadS2SClientID 는 월패드가 보유한 client_credentials 토큰의 client_id (공개 식별자, 비밀 아님).
	// authenticate()가 Tyk 주입 X-Client-Id 와 대조해 월패드 SERVICE 신원→omnihub:resident 매핑을 게이트한다(auth.md §2.1, D26 #2).
	WallpadS2SClientID string
	// KakaoRESTKey 는 household 주소→lat/lon 파생용 Kakao Local 주소검색 키(GAP A 선택지 A).
	// 비밀이라 env 전용·미로깅. 미설정 시 lat/lon 파생을 생략한다(graceful degrade).
	KakaoRESTKey string
	// MockAuthScopes 는 MOCK_AUTH=true 세션이 합성하는 scope 집합(#10, test-bootstrap-tool §8 (B)).
	// MOCK_AUTH_SCOPES env(쉼표구분)로 재정의, 미설정 시 defaultMockAuthScopes(admin:* 포함 —
	// mock 으로 admin 라우트도 검증 가능). 테스트별 축소 가능(예: "omnihub:resident").
	MockAuthScopes []string
}

// defaultMockAuthScopes 는 MOCK_AUTH 세션 기본 scope. admin:* 포함이라 mock 으로 admin:* 게이트
// 라우트(member-profiles 목록 등)도 통과·검증된다(#10). 비-mock·프로덕션엔 무관(MockAuth=false).
var defaultMockAuthScopes = []string{"omnihub:resident", "omnihub:critical", "admin:*"}

// parseMockAuthScopes parses MOCK_AUTH_SCOPES(쉼표구분, 공백 trim, 빈 토큰 제거). 미설정/빈 값은
// defaultMockAuthScopes 복사본을 돌려준다.
func parseMockAuthScopes(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return append([]string(nil), defaultMockAuthScopes...)
	}
	var out []string
	for _, s := range strings.Split(raw, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return append([]string(nil), defaultMockAuthScopes...)
	}
	return out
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

	// 영속 DB는 runtimeDir(휘발성)이 아니라 FHS durable 디렉토리에 둔다 (DESIGN.md "영속 DB 경로 규칙").
	// matter(index.js getStorageDir)와 동일 해석: OMNIHUB_VAR_DIR → /var/lib/omnihub → ~/.omnihub → /tmp/omnihub.
	dbPath := os.Getenv("DB_PATH")
	if dbPath == "" {
		dbPath = filepath.Join(durableDir(), "gateway.db")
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

	// Supervisor 는 TCP 단일 모델(컨테이너화 — UDS 없음). 미설정 시 canonical supervisor:50056.
	supervisorGRPC := os.Getenv("OMNIHUB_SUPERVISOR_GRPC")
	if supervisorGRPC == "" {
		supervisorGRPC = "supervisor:50056"
	}

	// 월패드 client_id (공개 식별자). 미설정 시 seed 정본값 wallpad-s2s.
	wallpadClientID := os.Getenv("WALLPAD_S2S_CLIENT_ID")
	if wallpadClientID == "" {
		wallpadClientID = "wallpad-s2s"
	}

	GlobalConfig = &Config{
		Port:               port,
		MockAuth:           mockAuth,
		DBPath:             dbPath,
		RedisSocket:        redisSocket,
		GatewayGRPC:        gatewayGRPC,
		AgentGRPC:          agentGRPC,
		MatterGRPC:         matterGRPC,
		SupervisorGRPC:     supervisorGRPC,
		WallpadS2SClientID: wallpadClientID,
		// 비밀 — 미로깅(아래 log.Info 에 미포함).
		KakaoRESTKey:   os.Getenv("KAKAO_REST_API_KEY"),
		MockAuthScopes: parseMockAuthScopes(os.Getenv("MOCK_AUTH_SCOPES")),
	}

	log.Info("Configurations loaded",
		"port", GlobalConfig.Port,
		"mock_auth", GlobalConfig.MockAuth,
		"db_path", GlobalConfig.DBPath,
		"redis_socket", GlobalConfig.RedisSocket,
		"gateway_grpc", GlobalConfig.GatewayGRPC,
		"agent_grpc", GlobalConfig.AgentGRPC,
		"matter_grpc", GlobalConfig.MatterGRPC,
		"supervisor_grpc", GlobalConfig.SupervisorGRPC,
		"wallpad_s2s_client_id", GlobalConfig.WallpadS2SClientID,
	)
}

// durableDir resolves the FHS durable data directory for persistent DBs (DESIGN.md "영속 DB 경로 규칙").
// 우선순위: OMNIHUB_VAR_DIR 명시 → /var/lib/omnihub → ~/.omnihub → /tmp/omnihub (dev 폴백).
// matter(index.js getStorageDir)와 동일 규칙으로 두 서비스가 같은 durable 위치에 합의한다.
func durableDir() string {
	if d := os.Getenv("OMNIHUB_VAR_DIR"); d != "" {
		return d
	}
	home := os.Getenv("HOME")
	if home == "" {
		home = "/tmp"
	}
	for _, d := range []string{"/var/lib/omnihub", filepath.Join(home, ".omnihub")} {
		if err := checkDirWritable(d); err == nil {
			return d
		}
	}
	_ = os.MkdirAll("/tmp/omnihub", 0775)
	return "/tmp/omnihub"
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
