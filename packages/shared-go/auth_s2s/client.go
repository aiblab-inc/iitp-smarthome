// Package auth_s2s is the Go manual implementation of the aib-auth server-to-server
// (S2S) backchannel client, built to the canonical spec
// docs/reference/s2s_manual_integration_guide.md. Go is an "official-SDK-unsupported"
// language, so the three mandated concerns are ported to Go idioms here:
//
//  1. Security protocol — OAuth2 Client Credentials Bearer (X-Service-Key is retired).
//  2. Trace ID relay — dual X-Request-Id / X-Correlation-Id sourced from the canonical
//     logger.TraceContext (no stringly-typed context keys).
//  3. In-memory ETag cache — 60s TTL + If-None-Match conditional GET for the hot
//     single-profile path.
//
// Wire convention (v0.11.0): request/response JSON bodies are snake_case; query
// parameters remain camelCase (e.g. ?profileKey=). See endpoints.go for the DTOs.
package auth_s2s

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/MicahParks/keyfunc/v3"
	"github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/shared-go/logger"
)

var log = logger.New("auth_s2s")

const (
	// ProfileTTL is the in-memory cache lifetime for a single user profile (guide §3).
	ProfileTTL = 60 * time.Second
	// tokenRefreshMargin re-issues the S2S token this long before its expiry.
	tokenRefreshMargin = 10 * time.Second
	// httpTimeout bounds every backchannel call.
	httpTimeout = 5 * time.Second
)

// S2sError is returned for any backchannel response with HTTP status >= 400. It
// preserves the stable machine code (`{"error": ...}`, snake_case) so callers can
// branch on it — e.g. the PIN error codes — without matching the human message
// (guide §1②, §4⑪). The OAuth token endpoint's `error_description` maps to Message.
type S2sError struct {
	StatusCode int
	Code       string
	Message    string
}

func (e *S2sError) Error() string {
	return fmt.Sprintf("aib-auth S2S %d: %s (%s)", e.StatusCode, e.Code, e.Message)
}

// AsS2sError unwraps err to an *S2sError, reporting whether it matched.
func AsS2sError(err error) (*S2sError, bool) {
	if se, ok := errors.AsType[*S2sError](err); ok {
		return se, true
	}
	return nil, false
}

// AuthS2sClient is a thread-safe aib-auth S2S backchannel client. A single instance
// is safe for concurrent use and should be shared process-wide.
type AuthS2sClient struct {
	baseURL      string
	clientID     string
	clientSecret string
	httpClient   *http.Client

	tokenMu        sync.Mutex
	cachedToken    string
	tokenExpiresAt time.Time

	cacheMu      sync.RWMutex
	profileCache map[string]*cacheEntry

	// JWKS verifier for inbound service-token local verification (verify.go,
	// s2s_manual_integration_guide §5). Lazily initialized once; the keyfunc owns a
	// process-lifetime JWKS refresh goroutine.
	jwksOnce    sync.Once
	jwksKeyfunc keyfunc.Keyfunc
	jwksErr     error
}

type cacheEntry struct {
	etag      string
	data      *S2sUserProfile
	expiresAt time.Time
}

// NewClient constructs a client targeting the auth-server base URL (internal network,
// e.g. http://auth-server:3000 — never exposed externally).
func NewClient(baseURL, clientID, clientSecret string) *AuthS2sClient {
	return &AuthS2sClient{
		baseURL:      strings.TrimRight(baseURL, "/"),
		clientID:     clientID,
		clientSecret: clientSecret,
		httpClient:   &http.Client{Timeout: httpTimeout},
		profileCache: make(map[string]*cacheEntry),
	}
}

// getToken returns a cached S2S Bearer token, refreshing near expiry under a
// double-checked lock so concurrent callers trigger at most one token request.
func (c *AuthS2sClient) getToken(ctx context.Context) (string, error) {
	c.tokenMu.Lock()
	if c.cachedToken != "" && time.Now().Add(tokenRefreshMargin).Before(c.tokenExpiresAt) {
		tok := c.cachedToken
		c.tokenMu.Unlock()
		return tok, nil
	}
	c.tokenMu.Unlock()

	c.tokenMu.Lock()
	defer c.tokenMu.Unlock()
	if c.cachedToken != "" && time.Now().Add(tokenRefreshMargin).Before(c.tokenExpiresAt) {
		return c.cachedToken, nil
	}

	body, _ := json.Marshal(map[string]string{
		"grant_type":    "client_credentials",
		"client_id":     c.clientID,
		"client_secret": c.clientSecret,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/auth/token", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	relayTrace(ctx, req)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("S2S token request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", parseError(ctx, resp)
	}

	var tr struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tr); err != nil {
		return "", fmt.Errorf("failed to decode S2S token response: %w", err)
	}
	c.cachedToken = tr.AccessToken
	c.tokenExpiresAt = time.Now().Add(time.Duration(tr.ExpiresIn) * time.Second)
	return c.cachedToken, nil
}

// relayTrace injects the dual trace IDs from the canonical logger.TraceContext into
// an outbound request (guide §2). Correlation falls back to request ID when absent.
func relayTrace(ctx context.Context, req *http.Request) {
	tc, ok := logger.TraceFromContext(ctx)
	if !ok || tc.RequestID == "" {
		return
	}
	req.Header.Set("X-Request-Id", tc.RequestID)
	corr := tc.CorrelationID
	if corr == "" {
		corr = tc.RequestID
	}
	req.Header.Set("X-Correlation-Id", corr)
}

// newRequest builds an authenticated, trace-relayed JSON request.
func (c *AuthS2sClient) newRequest(ctx context.Context, method, path string, body []byte) (*http.Request, error) {
	token, err := c.getToken(ctx)
	if err != nil {
		return nil, err
	}
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, r)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	relayTrace(ctx, req)
	return req, nil
}

// requestOptions tunes per-call retry behavior.
type requestOptions struct {
	// retryOn401 refreshes the service token and retries once on 401 (token expiry).
	// It is deliberately 401-only: 403/404/410 are never retried, so permanent and
	// domain errors surface — critical for PIN (403) and OTT scope mismatch (403).
	retryOn401 bool
}

// do performs a request with optional single 401-retry.
func (c *AuthS2sClient) do(ctx context.Context, method, path string, body []byte, opts requestOptions) (*http.Response, error) {
	req, err := c.newRequest(ctx, method, path, body)
	if err != nil {
		return nil, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("S2S request %s %s failed: %w", method, path, err)
	}
	if opts.retryOn401 && resp.StatusCode == http.StatusUnauthorized {
		resp.Body.Close()
		c.ClearTokenCache()
		req2, err := c.newRequest(ctx, method, path, body)
		if err != nil {
			return nil, err
		}
		resp, err = c.httpClient.Do(req2)
		if err != nil {
			return nil, fmt.Errorf("S2S request %s %s retry failed: %w", method, path, err)
		}
	}
	return resp, nil
}

// readJSON decodes a 2xx response into v, converting any >=400 status to *S2sError.
// It always closes the body.
func readJSON(ctx context.Context, resp *http.Response, v any) error {
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return parseError(ctx, resp)
	}
	if v == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(v)
}

// readError parses an error envelope ({error, message} or OAuth {error, error_description})
// into an *S2sError without logging. The body is consumed but not closed.
func readError(resp *http.Response) *S2sError {
	b, _ := io.ReadAll(resp.Body)
	se := &S2sError{StatusCode: resp.StatusCode}
	var env struct {
		Error            string `json:"error"`
		Message          string `json:"message"`
		ErrorDescription string `json:"error_description"`
	}
	if json.Unmarshal(b, &env) == nil {
		se.Code = env.Error
		se.Message = env.Message
		if se.Message == "" {
			se.Message = env.ErrorDescription
		}
	}
	if se.Code == "" {
		se.Code = "unknown_error"
		if se.Message == "" {
			se.Message = strings.TrimSpace(string(b))
		}
	}
	return se
}

// parseError parses and logs an error response at Error level (guide §1②), then
// returns it. The body is consumed but not closed (caller defers Close).
func parseError(ctx context.Context, resp *http.Response) *S2sError {
	se := readError(resp)
	logger.FromContext(ctx, log).Error("aib-auth S2S error response",
		"status", se.StatusCode, "code", se.Code, "message", se.Message)
	return se
}

// ClearTokenCache forces a fresh service token on the next request.
func (c *AuthS2sClient) ClearTokenCache() {
	c.tokenMu.Lock()
	c.cachedToken = ""
	c.tokenExpiresAt = time.Time{}
	c.tokenMu.Unlock()
}

// InvalidateUser drops a user's profile from the local cache (guide §3.5). Call after
// locally mutating that user's state to avoid serving a stale cached profile.
func (c *AuthS2sClient) InvalidateUser(id string) {
	c.cacheMu.Lock()
	delete(c.profileCache, id)
	c.cacheMu.Unlock()
}
