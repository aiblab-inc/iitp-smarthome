package main

import (
	"os"
	"path/filepath"
)

// Config holds all configurations for the Gateway service
type Config struct {
	Port        string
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
	// WallpadS2SSecret 는 월패드 client_credentials 자격(wallpad-s2s)의 비밀이다(WALLPAD_S2S_CLIENT_SECRET).
	// 변수명은 시스템 규약·시드 소스와 동일해야 한다 — aib-auth 가 이 값으로 wallpad-s2s 클라이언트를
	// 시드(.env WALLPAD_S2S_CLIENT_SECRET)하므로, 브로커가 제시하는 secret 도 같은 값이어야 인증된다.
	// 브라우저 번들엔 절대 들어가지 않으며 Gateway 브로커(/api/wallpad/bootstrap-token)가 서버측에서만
	// 사용한다. 비밀이라 env 전용·미로깅(아래 log.Info 에 미포함).
	WallpadS2SSecret string
	// WallpadBootstrapTrustedCIDR 는 키리스 브로커 라우트의 신뢰 네트워크 게이트 CIDR
	// (WALLPAD_BOOTSTRAP_TRUSTED_CIDR, 예 `10.0.0.0/8`). 미설정/오설정 시 브로커는 fail-closed(500)
	// 라 토큰을 발급하지 않는다(배포는 반드시 설정 — dev 는 loopback 127.0.0.0/8 포함 필요).
	WallpadBootstrapTrustedCIDR string
	// KakaoRESTKey 는 household 주소→lat/lon 파생용 Kakao Local 주소검색 키(GAP A 선택지 A).
	// 비밀이라 env 전용·미로깅. 미설정 시 lat/lon 파생을 생략한다(graceful degrade).
	KakaoRESTKey string
	// AuthServerURL·S2SClientID·S2SClientSecret 는 aib-auth S2S(gateway-s2s) 자격 — 전부 필수.
	// 미설정 시 토큰 발급·PIN 위임·프로필 미러가 런타임 403 으로 깨진다(과거 silent 기본값 회귀).
	// ValidateRequiredConfig()가 기동 시점에 fail-fast 로 단언한다. Secret 은 비밀 — 미로깅.
	AuthServerURL   string
	S2SClientID     string
	S2SClientSecret string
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
		DBPath:             dbPath,
		RedisSocket:        redisSocket,
		GatewayGRPC:        gatewayGRPC,
		AgentGRPC:          agentGRPC,
		MatterGRPC:         matterGRPC,
		SupervisorGRPC:     supervisorGRPC,
		WallpadS2SClientID: wallpadClientID,
		// 비밀 — 미로깅(아래 log.Info 에 미포함).
		WallpadS2SSecret:            os.Getenv("WALLPAD_S2S_CLIENT_SECRET"),
		WallpadBootstrapTrustedCIDR: os.Getenv("WALLPAD_BOOTSTRAP_TRUSTED_CIDR"),
		KakaoRESTKey:                os.Getenv("KAKAO_REST_API_KEY"),
		// 필수 S2S 자격 — 존재 검증은 ValidateRequiredConfig()(미로깅).
		AuthServerURL:   os.Getenv("AUTH_SERVER_URL"),
		S2SClientID:     os.Getenv("S2S_CLIENT_ID"),
		S2SClientSecret: os.Getenv("S2S_CLIENT_SECRET"),
	}

	log.Info("Configurations loaded",
		"port", GlobalConfig.Port,
		"db_path", GlobalConfig.DBPath,
		"redis_socket", GlobalConfig.RedisSocket,
		"gateway_grpc", GlobalConfig.GatewayGRPC,
		"agent_grpc", GlobalConfig.AgentGRPC,
		"matter_grpc", GlobalConfig.MatterGRPC,
		"supervisor_grpc", GlobalConfig.SupervisorGRPC,
		"wallpad_s2s_client_id", GlobalConfig.WallpadS2SClientID,
		"wallpad_bootstrap_trusted_cidr", GlobalConfig.WallpadBootstrapTrustedCIDR,
	)
}

// ValidateRequiredConfig 는 기동 시점(LoadConfig 직후·DB/Redis/gRPC 초기화 이전)에 필수 설정을
// 단일 지점에서 단언한다. 필수 S2S 자격이 없으면 fail-fast(os.Exit(1)) — 과거 이 검증이 gRPC 서버
// 기동 이후에야 인라인으로 흩어져 있어, 누락 시 전체 초기화 후에야 실패했다(P2b: 조기·단일 게이트).
//
// 월패드 배포 설정(WALLPAD_*)은 "미설정 시 라우트 fail-closed"가 의도된 degrade 라 기동을 막지
// 않는다 — 대신 조기 WARN 으로 운영자에게 신호를 줘, bootstrap 첫 호출 때의 런타임 502/500 이
// 놀라움이 되지 않게 한다(정본 auth.md §2.1·svc-gateway).
func ValidateRequiredConfig() {
	if GlobalConfig.AuthServerURL == "" {
		log.Error("CRITICAL: AUTH_SERVER_URL is required", "event", "service.startup_failed")
		os.Exit(1)
	}
	if GlobalConfig.S2SClientID == "" || GlobalConfig.S2SClientSecret == "" {
		log.Error("CRITICAL: S2S_CLIENT_ID and S2S_CLIENT_SECRET are required (gateway-s2s client)",
			"event", "service.startup_failed")
		os.Exit(1)
	}

	// 월패드 브로커 degrade 설정 — 조기 경고(비치명).
	if GlobalConfig.WallpadS2SSecret == "" {
		log.Warn("WALLPAD_S2S_CLIENT_SECRET unset — wallpad bootstrap-token route will fail (upstream 502)",
			"event", "config.wallpad_degraded")
	}
	if _, err := parseTrustedCIDRs(GlobalConfig.WallpadBootstrapTrustedCIDR); err != nil {
		log.Warn("WALLPAD_BOOTSTRAP_TRUSTED_CIDR unset/invalid — wallpad bootstrap-token route fail-closed (403/500)",
			"err", err, "event", "config.wallpad_degraded")
	}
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
