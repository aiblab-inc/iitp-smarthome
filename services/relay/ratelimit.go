package main

import (
	"sync"

	"golang.org/x/time/rate"
)

// rateLimiter — 확장별 토큰버킷(중앙 레이트리밋, §5). 이름 집합은 설치 확장 수라 unbounded 허용(소수).
type rateLimiter struct {
	mu       sync.Mutex
	limiters map[string]*rate.Limiter
	r        rate.Limit
	b        int
}

func newRateLimiter(r rate.Limit, b int) *rateLimiter {
	return &rateLimiter{limiters: map[string]*rate.Limiter{}, r: r, b: b}
}

// allow 는 해당 확장의 버킷에서 토큰 1개를 시도한다(없으면 생성). 초과 시 false → RESOURCE_EXHAUSTED.
func (l *rateLimiter) allow(name string) bool {
	l.mu.Lock()
	lim, ok := l.limiters[name]
	if !ok {
		lim = rate.NewLimiter(l.r, l.b)
		l.limiters[name] = lim
	}
	l.mu.Unlock()
	return lim.Allow()
}
