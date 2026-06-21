package auth_s2s

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/shared-go/logger"
)

// writeJSON is a tiny helper for mock handlers.
func writeJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

const tokenBody = `{"access_token":"svc-tok","token_type":"Bearer","expires_in":3600}`

// TestWireContractSnakeCase pins the v0.11.0 snake_case body contract. A camelCase
// regression (userScopes / profileData / expectedScope) would zero-decode and fail.
func TestWireContractSnakeCase(t *testing.T) {
	var verifyBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/auth/token":
			writeJSON(w, 200, tokenBody)
		case "/internal/ott/verify":
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, &verifyBody)
			writeJSON(w, 200, `{"active":true,"user":{"id":"u1","email":"u@e.com","name":"테스터"},`+
				`"roles":["resident"],"groups":["g1"],"user_scopes":["omnihub:resident"],`+
				`"scope":"tmp:auth:ws:execute","metadata":null}`)
		case "/internal/users/u1/profile":
			w.Header().Set("ETag", `"v1"`)
			writeJSON(w, 200, `{"id":"u1","email":"u@e.com","name":"테스터","roles":["resident"],`+
				`"status":"ACTIVE","groups":["g1"],"profile_data":{"accounts":{"telegram":"123"}},`+
				`"updated_at":"2026-06-18T10:30:00Z"}`)
		case "/internal/users/u1/scopes":
			writeJSON(w, 200, `{"user_id":"u1","active":["omnihub:resident"],"elevatable":["omnihub:critical"]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "cid", "secret")
	ctx := context.Background()

	v, err := c.VerifyOneTimeToken(ctx, "ott", "tmp:auth:ws:execute")
	if err != nil {
		t.Fatalf("VerifyOneTimeToken: %v", err)
	}
	if len(v.UserScopes) != 1 || v.UserScopes[0] != "omnihub:resident" {
		t.Errorf("user_scopes decode failed (camelCase regression?): %v", v.UserScopes)
	}
	if v.User == nil || v.User.Name != "테스터" {
		t.Errorf("verify user parse failed: %+v", v.User)
	}
	if _, ok := verifyBody["expected_scope"]; !ok {
		t.Errorf("verify request body missing expected_scope key: %v", verifyBody)
	}

	p, err := c.GetUserProfile(ctx, "u1")
	if err != nil {
		t.Fatalf("GetUserProfile: %v", err)
	}
	if p.ProfileData == nil || p.ProfileData["accounts"] == nil {
		t.Errorf("profile_data decode failed (camelCase regression?): %+v", p.ProfileData)
	}
	if p.UpdatedAt == "" {
		t.Errorf("updated_at decode failed: %q", p.UpdatedAt)
	}

	s, err := c.GetUserScopes(ctx, "u1")
	if err != nil {
		t.Fatalf("GetUserScopes: %v", err)
	}
	if s.UserID != "u1" || len(s.Active) != 1 || len(s.Elevatable) != 1 {
		t.Errorf("scopes decode failed (user_id/active/elevatable): %+v", s)
	}
}

// TestUpdateUserProfileWriteThrough is the load-bearing test for the B3 write: it pins
// the snake_case request body (profile_data), the null=delete contract surviving marshal,
// and — the whole point of the call — that a successful write InvalidateUser(id)s so the
// next GetUserProfile re-fetches instead of serving the pre-write cache.
func TestUpdateUserProfileWriteThrough(t *testing.T) {
	var getCalls, putCalls int32
	var putBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/auth/token":
			writeJSON(w, 200, tokenBody)
		case r.URL.Path == "/internal/users/u1/profile" && r.Method == http.MethodGet:
			atomic.AddInt32(&getCalls, 1)
			w.Header().Set("ETag", `"v1"`)
			writeJSON(w, 200, `{"id":"u1","name":"테스터","profile_data":{"old":"x"}}`)
		case r.URL.Path == "/internal/users/u1/profile" && r.Method == http.MethodPut:
			atomic.AddInt32(&putCalls, 1)
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, &putBody)
			w.Header().Set("ETag", `"v2"`)
			writeJSON(w, 200, `{"id":"u1","name":"테스터","profile_data":{"mobility":"wheelchair"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "cid", "secret")
	ctx := context.Background()

	// Seed the cache with a pre-write GET.
	if _, err := c.GetUserProfile(ctx, "u1"); err != nil {
		t.Fatalf("seed GetUserProfile: %v", err)
	}

	// Write: overwrite one key, delete another (nil → null).
	updated, err := c.UpdateUserProfile(ctx, "u1", map[string]any{"mobility": "wheelchair", "old": nil})
	if err != nil {
		t.Fatalf("UpdateUserProfile: %v", err)
	}
	if updated.ProfileData["mobility"] != "wheelchair" {
		t.Errorf("response decode failed: %+v", updated.ProfileData)
	}

	// Request body must be snake_case profile_data, with the null-delete key preserved.
	pd, ok := putBody["profile_data"].(map[string]any)
	if !ok {
		t.Fatalf("request body missing snake_case profile_data: %v", putBody)
	}
	if pd["mobility"] != "wheelchair" {
		t.Errorf("profile_data.mobility not sent: %v", pd)
	}
	if v, present := pd["old"]; !present || v != nil {
		t.Errorf("null-delete key must marshal as present-and-null (old:null), got present=%v val=%v", present, v)
	}

	// The write must have invalidated the cache → next GET re-fetches (getCalls 1 → 2).
	if _, err := c.GetUserProfile(ctx, "u1"); err != nil {
		t.Fatalf("post-write GetUserProfile: %v", err)
	}
	if getCalls != 2 {
		t.Errorf("write must InvalidateUser → expected 2 GETs (pre + post-write re-fetch), got %d", getCalls)
	}
	if putCalls != 1 {
		t.Errorf("expected exactly 1 PUT, got %d", putCalls)
	}
}

// TestUpdateUserProfile401RetryOnce asserts the B3 write refreshes the service token and
// retries once on 401 (token expiry) — correct here because the merge is idempotent and
// has no PIN-domain 401 to mask (unlike IssuePinToken).
func TestUpdateUserProfile401RetryOnce(t *testing.T) {
	var putCalls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/auth/token" {
			writeJSON(w, 200, tokenBody)
			return
		}
		if atomic.AddInt32(&putCalls, 1) == 1 {
			writeJSON(w, 401, `{"error":"token_expired","message":"expired"}`)
			return
		}
		writeJSON(w, 200, `{"id":"u1","name":"테스터","profile_data":{"k":"v"}}`)
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "cid", "secret")
	if _, err := c.UpdateUserProfile(context.Background(), "u1", map[string]any{"k": "v"}); err != nil {
		t.Fatalf("expected 401 retry to succeed, got %v", err)
	}
	if putCalls != 2 {
		t.Errorf("expected exactly 2 PUTs (1 fail + 1 retry), got %d", putCalls)
	}
}

// TestTraceRelayFromLoggerContext asserts dual trace IDs are relayed from the
// canonical logger.TraceContext, with correlation falling back to request ID.
func TestTraceRelayFromLoggerContext(t *testing.T) {
	var gotReq, gotCorr string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/auth/token" {
			writeJSON(w, 200, tokenBody)
			return
		}
		gotReq = r.Header.Get("X-Request-Id")
		gotCorr = r.Header.Get("X-Correlation-Id")
		writeJSON(w, 200, `{"user_id":"u1","active":[],"elevatable":[]}`)
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "cid", "secret")

	// Correlation present
	ctx := logger.ContextWithTrace(context.Background(), "req-1", "corr-1")
	if _, err := c.GetUserScopes(ctx, "u1"); err != nil {
		t.Fatalf("GetUserScopes: %v", err)
	}
	if gotReq != "req-1" || gotCorr != "corr-1" {
		t.Errorf("trace relay: got req=%q corr=%q, want req-1/corr-1", gotReq, gotCorr)
	}

	// Correlation empty → falls back to request ID
	ctx2 := logger.ContextWithTrace(context.Background(), "req-2", "")
	if _, err := c.GetUserScopes(ctx2, "u1"); err != nil {
		t.Fatalf("GetUserScopes(2): %v", err)
	}
	if gotCorr != "req-2" {
		t.Errorf("trace relay fallback: got corr=%q, want req-2", gotCorr)
	}
}

// TestServiceToken401RetryOnce asserts a 401 (expired service token) triggers exactly
// one token refresh + retry, and then succeeds.
func TestServiceToken401RetryOnce(t *testing.T) {
	var tokenCalls, scopeCalls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/auth/token" {
			atomic.AddInt32(&tokenCalls, 1)
			writeJSON(w, 200, tokenBody)
			return
		}
		// First scopes hit → 401; subsequent → 200.
		if atomic.AddInt32(&scopeCalls, 1) == 1 {
			writeJSON(w, 401, `{"error":"token_expired","message":"expired"}`)
			return
		}
		writeJSON(w, 200, `{"user_id":"u1","active":["omnihub:resident"],"elevatable":[]}`)
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "cid", "secret")
	s, err := c.GetUserScopes(context.Background(), "u1")
	if err != nil {
		t.Fatalf("expected retry to succeed, got %v", err)
	}
	if len(s.Active) != 1 {
		t.Errorf("expected active scope after retry, got %+v", s)
	}
	if scopeCalls != 2 {
		t.Errorf("expected exactly 2 scope requests (1 fail + 1 retry), got %d", scopeCalls)
	}
	if tokenCalls != 2 {
		t.Errorf("expected token re-fetched on retry (2 token calls), got %d", tokenCalls)
	}
}

// TestVerifyInvalidTokenReturnsInactive asserts 403/404/410 map to Active:false (no
// error), while 400 (malformed) is a genuine error.
func TestVerifyInvalidTokenReturnsInactive(t *testing.T) {
	var status int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/auth/token" {
			writeJSON(w, 200, tokenBody)
			return
		}
		writeJSON(w, status, `{"error":"invalid_token","message":"nope"}`)
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "cid", "secret")
	ctx := context.Background()

	for _, st := range []int{http.StatusForbidden, http.StatusNotFound, http.StatusGone} {
		status = st
		v, err := c.VerifyOneTimeToken(ctx, "ott", "tmp:auth:ws:execute")
		if err != nil {
			t.Errorf("status %d: expected no error, got %v", st, err)
		}
		if v == nil || v.Active {
			t.Errorf("status %d: expected Active:false, got %+v", st, v)
		}
	}

	status = http.StatusBadRequest
	if _, err := c.VerifyOneTimeToken(ctx, "ott", "tmp:auth:ws:execute"); err == nil {
		t.Errorf("status 400: expected error (malformed), got nil")
	}
}

// TestProfileETagCacheAnd304 white-box tests the ETag pipeline: first 200 caches with
// ETag; an expired entry revalidates with If-None-Match and a 304 reuses + extends it.
func TestProfileETagCacheAnd304(t *testing.T) {
	var calls int32
	var gotINM string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/auth/token" {
			writeJSON(w, 200, tokenBody)
			return
		}
		atomic.AddInt32(&calls, 1)
		gotINM = r.Header.Get("If-None-Match")
		if gotINM == `"v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		writeJSON(w, 200, `{"id":"u1","name":"테스터","profile_data":{"k":"v"}}`)
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "cid", "secret")
	ctx := context.Background()

	// 1st call → 200, cached.
	p1, err := c.GetUserProfile(ctx, "u1")
	if err != nil {
		t.Fatalf("1st GetUserProfile: %v", err)
	}
	if p1.ProfileData["k"] != "v" {
		t.Fatalf("unexpected profile: %+v", p1)
	}

	// 2nd call within TTL → served from cache, no HTTP.
	if _, err := c.GetUserProfile(ctx, "u1"); err != nil {
		t.Fatalf("2nd GetUserProfile: %v", err)
	}
	if calls != 1 {
		t.Errorf("expected cache hit (1 server call), got %d", calls)
	}

	// Force entry stale → next call revalidates with If-None-Match → 304 → reuse.
	c.cacheMu.Lock()
	c.profileCache["u1"].expiresAt = time.Now().Add(-time.Second)
	c.cacheMu.Unlock()

	p3, err := c.GetUserProfile(ctx, "u1")
	if err != nil {
		t.Fatalf("3rd GetUserProfile: %v", err)
	}
	if calls != 2 {
		t.Errorf("expected revalidation (2 server calls), got %d", calls)
	}
	if gotINM != `"v1"` {
		t.Errorf("expected If-None-Match \"v1\" sent, got %q", gotINM)
	}
	if p3.ProfileData["k"] != "v" {
		t.Errorf("304 should reuse cached data, got %+v", p3)
	}

	// Entry life extended → next call is a cache hit again.
	if _, err := c.GetUserProfile(ctx, "u1"); err != nil {
		t.Fatalf("4th GetUserProfile: %v", err)
	}
	if calls != 2 {
		t.Errorf("expected 304 to extend TTL (still 2 calls), got %d", calls)
	}

	// InvalidateUser drops the entry → forces a fresh fetch.
	c.InvalidateUser("u1")
	if _, err := c.GetUserProfile(ctx, "u1"); err != nil {
		t.Fatalf("5th GetUserProfile: %v", err)
	}
	if calls != 3 {
		t.Errorf("expected InvalidateUser to force re-fetch (3 calls), got %d", calls)
	}
}

// TestIssuePinTokenSuccess asserts the happy path returns the target-user token.
func TestIssuePinTokenSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/auth/token" {
			writeJSON(w, 200, tokenBody)
			return
		}
		writeJSON(w, 200, `{"access_token":"user-tok","token_type":"Bearer","expires_in":600,`+
			`"scopes":["home:device:status:read"],"is_elevated":false}`)
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "cid", "secret")
	tok, err := c.IssuePinToken(context.Background(), "u1", "135790")
	if err != nil {
		t.Fatalf("IssuePinToken: %v", err)
	}
	if tok.AccessToken != "user-tok" || tok.ExpiresIn != 600 || tok.IsElevated {
		t.Errorf("unexpected PIN token: %+v", tok)
	}
}

// TestIssuePinTokenDomain401NoRetry is the load-bearing safety test: a domain 401
// (invalid_pin) must surface raw with its code, and must NOT be retried — a retry
// would mask it and burn a PIN attempt toward the 5-strike lockout.
func TestIssuePinTokenDomain401NoRetry(t *testing.T) {
	var pinCalls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/auth/token" {
			writeJSON(w, 200, tokenBody)
			return
		}
		atomic.AddInt32(&pinCalls, 1)
		writeJSON(w, 401, `{"error":"invalid_pin","message":"PIN이 일치하지 않습니다"}`)
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "cid", "secret")
	_, err := c.IssuePinToken(context.Background(), "u1", "000000")
	if err == nil {
		t.Fatal("expected error for invalid_pin, got nil")
	}
	se, ok := AsS2sError(err)
	if !ok {
		t.Fatalf("expected *S2sError, got %T: %v", err, err)
	}
	if se.Code != "invalid_pin" {
		t.Errorf("expected code invalid_pin surfaced raw, got %q", se.Code)
	}
	if pinCalls != 1 {
		t.Errorf("PIN 401 must NOT retry: expected exactly 1 request, got %d", pinCalls)
	}
}

// TestIssuePinToken403Permanent asserts a permanent 403 surfaces without retry.
func TestIssuePinToken403Permanent(t *testing.T) {
	var pinCalls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/auth/token" {
			writeJSON(w, 200, tokenBody)
			return
		}
		atomic.AddInt32(&pinCalls, 1)
		writeJSON(w, 403, `{"error":"insufficient_permissions","message":"천장 미설정"}`)
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "cid", "secret")
	_, err := c.IssuePinToken(context.Background(), "u1", "135790")
	se, ok := AsS2sError(err)
	if !ok || se.Code != "insufficient_permissions" {
		t.Fatalf("expected insufficient_permissions S2sError, got %v", err)
	}
	if pinCalls != 1 {
		t.Errorf("permanent 403 must NOT retry: expected 1 request, got %d", pinCalls)
	}
}
