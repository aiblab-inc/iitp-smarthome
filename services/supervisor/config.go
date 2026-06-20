package main

import (
	"os"
	"path/filepath"
)

// Config — Supervisor 런타임 구성. 모든 값은 env 주입(배포 시점) + 안전한 dev 폴백.
// 정본: extension-lifecycle.md §8.4·§7.3, DESIGN.md 확정규격, db-schema.md §8.
type Config struct {
	// gRPC 리슨 주소 — SupervisorService(Gateway 단독 호출자, core-net 한정, ipc-contracts §9 = supervisor:50056).
	ListenAddr string
	// 제어망 Redis (TCP 단일 모델 — UDS 폐기, DESIGN D1).
	RedisAddr string
	// supervisor.db 경로(확장 정본 — db-schema §8). 미설정 시 durableDir/supervisor.db.
	DBPath string
	// S2S caller-pin: 허용 호출자 client_id(= Gateway SEED_FILE S2S client_id). incoming ServiceAccessToken
	// 의 sub 와 일치해야 함(extension-lifecycle §8.4 검증 계약).
	GatewayClientID string
	// auth-core 공개키(PEM) 경로 — RS256 S2S 토큰 로컬 검증용 정적 마운트(JWKS fetch 불가, auth-net 무라우트).
	AuthPublicKeyPath string
	// S2S 토큰 audience 기대값(aud claim 검증).
	ExpectedAudience string
}

const (
	defaultListenAddr = ":50056"
	defaultRedisAddr  = "omnihub-redis:6379"
)

// LoadConfig 는 env 에서 구성을 읽는다(미설정 시 폴백).
func LoadConfig() Config {
	c := Config{
		ListenAddr:        envOr("SUPERVISOR_LISTEN_ADDR", defaultListenAddr),
		RedisAddr:         envOr("REDIS_ADDR", defaultRedisAddr),
		DBPath:            os.Getenv("DB_PATH"),
		GatewayClientID:   os.Getenv("GATEWAY_CLIENT_ID"),
		AuthPublicKeyPath: os.Getenv("AUTH_PUBLIC_KEY_PATH"),
		ExpectedAudience:  envOr("S2S_EXPECTED_AUDIENCE", "supervisor"),
	}
	if c.DBPath == "" {
		c.DBPath = filepath.Join(durableDir(), "supervisor.db")
	}
	return c
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// durableDir — FHS 영속 데이터 디렉터리 해석(DESIGN "영속 DB 경로 규칙").
// 우선순위: OMNIHUB_VAR_DIR → /var/lib/omnihub → ~/.omnihub → /tmp/omnihub (dev 폴백).
// gateway/config.go·matter getStorageDir 와 동일 규칙으로 durable 위치에 합의한다.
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
	_ = os.MkdirAll("/tmp/omnihub", 0o775)
	return "/tmp/omnihub"
}

func checkDirWritable(path string) error {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		if err := os.MkdirAll(path, 0o775); err != nil {
			return err
		}
	}
	dummy := filepath.Join(path, ".omnihub_write_test")
	f, err := os.OpenFile(dummy, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o666)
	if err != nil {
		return err
	}
	f.Close()
	_ = os.Remove(dummy)
	return nil
}
