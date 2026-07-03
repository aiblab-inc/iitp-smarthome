package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"
)

// jsonResponse helper to respond with JSON structured payloods
func jsonResponse(w http.ResponseWriter, statusCode int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(statusCode)
	_ = json.NewEncoder(w).Encode(data)
}

// withCORS wraps a handler with the gateway's permissive CORS headers and short-circuits the
// OPTIONS preflight. Access-Control-Allow-Methods MUST list every non-simple method the SPA uses
// (PUT·DELETE trigger a preflight; absence blocks them in the browser even though direct-handler
// unit tests pass). GET/POST are simple but listed for completeness.
// Allow-Headers MUST list every non-simple request header the SPA/wallpad send cross-origin:
// Authorization(JWT Bearer 전 라우트)·X-Presence-Token(presence heartbeat)은 preflight 에서
// 화이트리스트되지 않으면 dev cross-origin(vite→Tyk 직타격, options_passthrough 로 이 핸들러가 preflight 응답)
// 에서 브라우저가 본요청을 차단한다. Content-Type 은 simple 이지만 명시.
func withCORS(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization,Content-Type,X-Request-Id,X-Correlation-Id,X-Presence-Token")
		// RFC 9470 step-up: critical 부족 시 authorize 가 403 + `WWW-Authenticate: insufficient_scope` 를 발행하고
		// 브라우저 SDK(fetchWithStepUp)가 이 헤더를 읽어 승격 모달→elevate→재시도한다. 비-simple 응답 헤더라
		// cross-origin 에선 Expose-Headers 에 명시해야 JS 가 읽을 수 있다(누락 시 챌린지 미감지→모달 미표시→403 직노출).
		w.Header().Set("Access-Control-Expose-Headers", "WWW-Authenticate")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		h(w, r)
	}
}

func computeETag(data []byte) string {
	sum := sha256.Sum256(data)
	return fmt.Sprintf(`"%x"`, sum[:8])
}

// responseCache is a simple in-memory cache with ETag and 60-second TTL.
type responseCache struct {
	mu        sync.RWMutex
	data      []byte
	etag      string
	expiresAt time.Time
}

func (c *responseCache) get() (data []byte, etag string, valid bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if time.Now().Before(c.expiresAt) {
		return c.data, c.etag, true
	}
	return nil, "", false
}

func (c *responseCache) set(data []byte, etag string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.data = data
	c.etag = etag
	c.expiresAt = time.Now().Add(60 * time.Second)
}

func (c *responseCache) invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.expiresAt = time.Time{}
}

type responseWriter struct {
	http.ResponseWriter
	statusCode int
}

func (rw *responseWriter) WriteHeader(code int) {
	rw.statusCode = code
	rw.ResponseWriter.WriteHeader(code)
}

func (rw *responseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := rw.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, fmt.Errorf("response writer does not implement http.Hijacker")
	}
	return hijacker.Hijack()
}
