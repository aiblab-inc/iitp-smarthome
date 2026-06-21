package auth_s2s

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/shared-go/logger"
)

// ─── DTOs (v0.11.0 wire bodies are snake_case) ──────────────────────────────────

// S2sUserProfile is a user's full profile (guide §4①). ProfileData carries the
// dynamic profile map; the consumer mirrors it as-is.
type S2sUserProfile struct {
	ID          string         `json:"id"`
	Email       string         `json:"email"`
	Name        string         `json:"name"`
	Roles       []string       `json:"roles"`
	Status      string         `json:"status"`
	Groups      []string       `json:"groups"`
	ProfileData map[string]any `json:"profile_data"`
	UpdatedAt   string         `json:"updated_at"`
}

// OttUser is the identity carried by an OTT verification result.
type OttUser struct {
	ID    string `json:"id"`
	Email string `json:"email"`
	Name  string `json:"name"`
}

// OttVerifyResponse is the result of consuming a one-time token (guide §4④). For an
// active token, UserScopes holds the active (autoGrant) scopes — the authorization
// basis. Roles are identity labels only (not used for authz).
type OttVerifyResponse struct {
	Active     bool     `json:"active"`
	User       *OttUser `json:"user"`
	Roles      []string `json:"roles"`
	Groups     []string `json:"groups"`
	UserScopes []string `json:"user_scopes"`
	Scope      string   `json:"scope"`
	Metadata   any      `json:"metadata"`
}

// UserScopesResponse splits a user's effective scopes into active (JWT-autoGrant) and
// elevatable (obtainable only via ElevateToken step-up) (guide §4⑥).
type UserScopesResponse struct {
	UserID     string   `json:"user_id"`
	Active     []string `json:"active"`
	Elevatable []string `json:"elevatable"`
}

// SearchParams are the supported user-search filters (guide §4③). Role and group
// search are intentionally absent — the server does not support them.
type SearchParams struct {
	Email        string
	Status       string
	ProfileKey   string
	ProfileValue string
	Page         int
	Take         int
}

// SearchResponse is the paginated search result (common v0.11.0 envelope).
type SearchResponse struct {
	Data       []S2sUserProfile `json:"data"`
	Total      int64            `json:"total"`
	TotalPages int64            `json:"total_pages"`
	Page       int              `json:"page"`
	Take       int              `json:"take"`
}

// PinTokenResponse is a short-lived UserAccessToken minted in the target user's name
// (guide §4⑪). The token is the target user's credential — never cache it.
type PinTokenResponse struct {
	AccessToken string   `json:"access_token"`
	TokenType   string   `json:"token_type"`
	ExpiresIn   int64    `json:"expires_in"`
	Scopes      []string `json:"scopes"`
	IsElevated  bool     `json:"is_elevated"`
}

// ─── Endpoint methods ───────────────────────────────────────────────────────────
//
// Implemented surface = the methods OmniHub consumes plus the OTT/PIN core:
// GetUserProfile, UpdateUserProfile (B3 write), VerifyOneTimeToken, GetUserScopes,
// SearchUsers, IssuePinToken, InvalidateUser. The guide (backend_s2s_sdk_guide §6) also defines six pure-lookup
// methods — batchGetUsers, getPeers, getRole, getRoleMembers, getGroup,
// getGroupMembers — deliberately omitted here: they have no consumer, and CLAUDE.md
// mandates the simplest design. Add them (paginated `{data,total,total_pages,...}`
// envelope) when a caller actually needs one, rather than landing untested surface.

// GetUserProfile fetches a single user profile through a 60s in-memory TTL + ETag
// conditional cache (guide §3): a fresh entry is served from memory; a stale entry
// revalidates with If-None-Match and, on 304, has its life extended 60s. The returned
// *S2sUserProfile is the cache-shared instance — treat it as read-only; copy before mutating.
func (c *AuthS2sClient) GetUserProfile(ctx context.Context, id string) (*S2sUserProfile, error) {
	c.cacheMu.RLock()
	cached := c.profileCache[id]
	c.cacheMu.RUnlock()
	if cached != nil && cached.expiresAt.After(time.Now()) {
		return cached.data, nil
	}

	etag := ""
	if cached != nil {
		etag = cached.etag
	}

	resp, err := c.doProfile(ctx, id, etag)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized { // service-token expiry → refresh + retry once
		resp.Body.Close()
		c.ClearTokenCache()
		resp, err = c.doProfile(ctx, id, etag)
		if err != nil {
			return nil, err
		}
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == http.StatusNotModified:
		if cached == nil {
			return nil, fmt.Errorf("profile 304 received but no local cache present")
		}
		c.cacheMu.Lock()
		cached.expiresAt = time.Now().Add(ProfileTTL)
		c.cacheMu.Unlock()
		return cached.data, nil

	case resp.StatusCode >= 400:
		return nil, parseError(ctx, resp)

	default:
		var p S2sUserProfile
		if err := json.NewDecoder(resp.Body).Decode(&p); err != nil {
			return nil, fmt.Errorf("failed to decode profile: %w", err)
		}
		c.cacheMu.Lock()
		c.profileCache[id] = &cacheEntry{
			etag:      resp.Header.Get("ETag"),
			data:      &p,
			expiresAt: time.Now().Add(ProfileTTL),
		}
		c.cacheMu.Unlock()
		return &p, nil
	}
}

// doProfile issues one GET /internal/users/{id}/profile with an optional If-None-Match.
func (c *AuthS2sClient) doProfile(ctx context.Context, id, etag string) (*http.Response, error) {
	req, err := c.newRequest(ctx, http.MethodGet, "/internal/users/"+id+"/profile", nil)
	if err != nil {
		return nil, err
	}
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("profile request failed: %w", err)
	}
	return resp, nil
}

// UpdateUserProfile merges profile_data into a target user's profile over S2S
// (PUT /internal/users/{id}/profile — the write pair of GetUserProfile, aib-auth B3).
// The map is a PARTIAL update mirroring the user's own UpdateMe: a provided key
// overwrites, a key whose value is nil is DELETED, and unspecified keys are preserved
// (the merge runs server-side). Authz is coarse — a valid service token is the only
// gate; the caller (Gateway) enforces admin:*/self at its own route.
//
// On success the user's cached profile is dropped so the next GetUserProfile
// revalidates against the new ETag. Retries once on 401 (service-token expiry only):
// the merge is idempotent and B3 has no PIN-style domain 401 to mask, so a retry is safe.
func (c *AuthS2sClient) UpdateUserProfile(ctx context.Context, id string, profileData map[string]any) (*S2sUserProfile, error) {
	body, err := json.Marshal(map[string]any{"profile_data": profileData})
	if err != nil {
		return nil, fmt.Errorf("failed to encode profile_data: %w", err)
	}
	resp, err := c.do(ctx, http.MethodPut, "/internal/users/"+id+"/profile", body, requestOptions{retryOn401: true})
	if err != nil {
		return nil, err
	}
	var out S2sUserProfile
	if err := readJSON(ctx, resp, &out); err != nil {
		return nil, err
	}
	c.InvalidateUser(id) // drop the now-stale cached profile after a successful write
	return &out, nil
}

// VerifyOneTimeToken verifies and atomically consumes a one-time token (guide §4④,
// backend_s2s_sdk_guide §4). Identity confirmation only — authorization is the
// caller's job via the returned UserScopes / GetUserScopes.
//
// Result vs error (guide-faithful): an invalid token — missing (404), consumed
// (410), or scope mismatch (403) — is NOT an error; it returns Active:false (logged
// at Warn for diagnosability, since a misconfigured service token also yields 403).
// Errors are reserved for malformed requests (400), persistent auth (401 after one
// refresh), and infrastructure (5xx / network).
func (c *AuthS2sClient) VerifyOneTimeToken(ctx context.Context, token, expectedScope string) (*OttVerifyResponse, error) {
	body, _ := json.Marshal(map[string]string{
		"token":          token,
		"expected_scope": expectedScope,
	})
	resp, err := c.do(ctx, http.MethodPost, "/internal/ott/verify", body, requestOptions{retryOn401: true})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == http.StatusOK:
		var v OttVerifyResponse
		if err := json.NewDecoder(resp.Body).Decode(&v); err != nil {
			return nil, fmt.Errorf("failed to decode OTT verify response: %w", err)
		}
		return &v, nil

	case resp.StatusCode == http.StatusForbidden,
		resp.StatusCode == http.StatusNotFound,
		resp.StatusCode == http.StatusGone:
		se := readError(resp)
		logger.FromContext(ctx, log).Warn("OTT verify: token invalid/consumed/scope-mismatch",
			"status", se.StatusCode, "code", se.Code, "expected_scope", expectedScope)
		return &OttVerifyResponse{Active: false}, nil

	default:
		return nil, parseError(ctx, resp)
	}
}

// GetUserScopes returns a user's active and elevatable scopes (guide §4⑥) — the
// authorization basis for paths without a Tyk-injected identity (e.g. messenger).
func (c *AuthS2sClient) GetUserScopes(ctx context.Context, id string) (*UserScopesResponse, error) {
	resp, err := c.do(ctx, http.MethodGet, "/internal/users/"+id+"/scopes", nil, requestOptions{retryOn401: true})
	if err != nil {
		return nil, err
	}
	var out UserScopesResponse
	if err := readJSON(ctx, resp, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SearchUsers queries users by field filters with pagination (guide §4③). Query
// parameters stay camelCase; the take ceiling is 50.
func (c *AuthS2sClient) SearchUsers(ctx context.Context, p SearchParams) (*SearchResponse, error) {
	q := url.Values{}
	if p.Email != "" {
		q.Set("email", p.Email)
	}
	if p.Status != "" {
		q.Set("status", p.Status)
	}
	if p.ProfileKey != "" {
		q.Set("profileKey", p.ProfileKey)
	}
	if p.ProfileValue != "" {
		q.Set("profileValue", p.ProfileValue)
	}
	if p.Page > 0 {
		q.Set("page", strconv.Itoa(p.Page))
	}
	if p.Take > 0 {
		q.Set("take", strconv.Itoa(p.Take))
	}
	path := "/internal/users/search"
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}

	resp, err := c.do(ctx, http.MethodGet, path, nil, requestOptions{retryOn401: true})
	if err != nil {
		return nil, err
	}
	var out SearchResponse
	if err := readJSON(ctx, resp, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// IssuePinToken mints a short-lived UserAccessToken in the target user's name by
// server-verifying their PIN (guide §4⑪).
//
// SAFETY (ported from the official SDKs):
//   - The returned token is the TARGET USER's credential — never cache or reuse it;
//     attach it directly to the downstream call.
//   - This call does NOT auto-retry on 401: pin_not_set / invalid_pin are domain 401s,
//     and a token-refresh retry would both mask them and burn a PIN attempt toward
//     the 5-strike / 15-min lockout. The service token is validated proactively first,
//     so any 401 here is unambiguously PIN-domain and surfaces raw via *S2sError.
//   - 403 (insufficient_permissions / no_grantable_scopes) is permanent — surfaced raw.
//
// Branch on the returned *S2sError.Code (AsS2sError) for: pin_not_set, invalid_pin,
// pin_locked, insufficient_permissions, no_grantable_scopes, user_not_found.
func (c *AuthS2sClient) IssuePinToken(ctx context.Context, userID, pin string) (*PinTokenResponse, error) {
	if _, err := c.getToken(ctx); err != nil { // proactive: ensure the service token is fresh
		return nil, err
	}
	body, _ := json.Marshal(map[string]string{"user_id": userID, "pin": pin})

	req, err := c.newRequest(ctx, http.MethodPost, "/internal/token/pin", body)
	if err != nil {
		return nil, err
	}
	resp, err := c.httpClient.Do(req) // single attempt — no 401-retry, no caching
	if err != nil {
		return nil, fmt.Errorf("PIN token request failed: %w", err)
	}
	var out PinTokenResponse
	if err := readJSON(ctx, resp, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
