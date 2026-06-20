package main

import (
	"os"

	"golang.org/x/time/rate"
)

// Config — relay 런타임 구성(extension-lifecycle §5, ipc-contracts §8.3).
type Config struct {
	// gRPC 리슨 주소 — 0.0.0.0:50055(듀얼홈 core-net+ext-net, §145). 확장은 ext-net 인터페이스로 도달.
	ListenAddr string
	// 제어망 Redis(쓰기 대상). 확장은 Redis 무접근 — relay 만 씀(D20).
	RedisAddr string
	// 중앙 레이트리밋(확장별 토큰버킷, §5). r=초당 토큰, b=버스트.
	RatePerSec rate.Limit
	RateBurst  int
	// 페이로드 크기 가드 — Struct 직렬화(proto wire) 바이트 상한. 초과 시 INVALID_ARGUMENT(§5 설정 노브).
	PayloadMaxBytes int
}

const (
	defaultListenAddr      = "0.0.0.0:50055"
	defaultRedisAddr       = "omnihub-redis:6379"
	defaultRatePerSec      = rate.Limit(20) // 확장당 20 req/s
	defaultRateBurst       = 40
	defaultPayloadMaxBytes = 64 * 1024 // 64 KiB(슬롯 스냅샷 — kma forecast 등에 맞춰 상향 가능)
)

func LoadConfig() Config {
	return Config{
		ListenAddr:      envOr("RELAY_LISTEN_ADDR", defaultListenAddr),
		RedisAddr:       envOr("REDIS_ADDR", defaultRedisAddr),
		RatePerSec:      defaultRatePerSec,
		RateBurst:       defaultRateBurst,
		PayloadMaxBytes: defaultPayloadMaxBytes,
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
