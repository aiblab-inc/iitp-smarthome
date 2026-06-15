// Package health implements the self-heartbeat + multi-reader liveness model.
//
//   - 쓰기: 각 서비스가 omnihub:sys:health:{svc} 를 주기적으로 SET (EX TTL).
//   - 읽기: 누구든 EXISTS 로 생존 확인. TTL 만료 = 사망(하드 크래시 포함).
//   - graceful 종료: stop() 이 키를 DEL 하여 즉시 사망 신호(TTL 백스톱).
//   - 정본: design/redis-keys.md §8 (sys:health:{name}).
package health

import (
	"context"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	// Interval 은 heartbeat 주기, TTL 은 키 만료. Interval < TTL (3회 누락=사망).
	Interval = 5 * time.Second
	TTL      = 15 * time.Second
)

// Key returns the Redis health key for a service.
func Key(svc string) string { return "omnihub:sys:health:" + svc }

// StartHeartbeat 은 omnihub:sys:health:{svc} 를 Interval 마다 SET 하는 goroutine 을 띄운다.
// 반환된 stop() 은 heartbeat 를 멈추고 키를 DEL 한다(graceful 즉시 신호).
// 일시적 Redis 오류는 로그만 남기고 계속한다(서비스 크래시 금지).
func StartHeartbeat(ctx context.Context, rdb *redis.Client, svc string, log *slog.Logger) (stop func()) {
	key := Key(svc)
	write := func() {
		c, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if err := rdb.Set(c, key, time.Now().UTC().Format(time.RFC3339), TTL).Err(); err != nil {
			log.Warn("health heartbeat write failed", "service", svc, "err", err)
		}
	}
	write() // 즉시 1회

	hbCtx, cancel := context.WithCancel(ctx)
	go func() {
		t := time.NewTicker(Interval)
		defer t.Stop()
		for {
			select {
			case <-hbCtx.Done():
				return
			case <-t.C:
				write()
			}
		}
	}()

	return func() {
		cancel()
		// ctx 가 이미 취소됐을 수 있으므로 DEL 은 새 ctx 로.
		c, cc := context.WithTimeout(context.Background(), 2*time.Second)
		defer cc()
		_ = rdb.Del(c, key).Err()
		log.Info("health heartbeat stopped, key deleted", "service", svc)
	}
}

// IsAlive reports whether the service heartbeat key currently exists.
func IsAlive(ctx context.Context, rdb *redis.Client, svc string) bool {
	n, err := rdb.Exists(ctx, Key(svc)).Result()
	return err == nil && n > 0
}

// Statuses returns the alive-state of a known service list using a pipelined
// EXISTS (KEYS 스캔 금지 — Redis 블로킹 회피).
func Statuses(ctx context.Context, rdb *redis.Client, svcs []string) map[string]bool {
	out := make(map[string]bool, len(svcs))
	pipe := rdb.Pipeline()
	cmds := make(map[string]*redis.IntCmd, len(svcs))
	for _, s := range svcs {
		cmds[s] = pipe.Exists(ctx, Key(s))
	}
	_, _ = pipe.Exec(ctx)
	for s, c := range cmds {
		n, _ := c.Result()
		out[s] = n > 0
	}
	return out
}
