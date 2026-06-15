package auth_s2s

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"
)

// S2sUserProfile is the user profile returned by the aib-auth S2S API.
type S2sUserProfile struct {
	ID          string                 `json:"id"`
	Email       string                 `json:"email"`
	Name        string                 `json:"name"`
	Roles       []string               `json:"roles"`
	Status      string                 `json:"status"`
	Groups      []string               `json:"groups"`
	ProfileData map[string]any `json:"profileData"`
	UpdatedAt   string                 `json:"updatedAt"`
}

// UserScopesResponse holds a user's active and elevatable scopes.
type UserScopesResponse struct {
	UserID     string   `json:"userId"`
	Active     []string `json:"active"`
	Elevatable []string `json:"elevatable"`
}

// OttVerifyResponse is the response from the OTT verification endpoint.
type OttVerifyResponse struct {
	Active     bool     `json:"active"`
	User       *OttUser `json:"user"`
	Roles      []string `json:"roles"`
	Groups     []string `json:"groups"`
	UserScopes []string `json:"userScopes"` // active(autoGrant) scope — 인가 단일근거 (auth.md §2.1)
	Scope      string   `json:"scope"`      // OTT 자체 용도 scope (예: "tmp:auth:ws:execute")
	Metadata   any      `json:"metadata"`
}

// OttUser is the user field within OttVerifyResponse.
type OttUser struct {
	ID    string `json:"id"`
	Email string `json:"email"`
	Name  string `json:"name"`
}

// SearchParams holds the optional filters for SearchUsers. Zero-value fields are omitted.
type SearchParams struct {
	Email        string
	Role         string
	Group        string
	Status       string
	ProfileKey   string
	ProfileValue string
	Page         int
	Take         int
}

// SearchResponse is the paginated user search result. Each entry is a full profile.
type SearchResponse struct {
	Data       []S2sUserProfile `json:"data"`
	Total      int64            `json:"total"`
	TotalPages int64            `json:"totalPages"`
	Page       int              `json:"page"`
	Take       int              `json:"take"`
}

// PeerUser is a user entry returned by the peers endpoint.
type PeerUser struct {
	ID     string   `json:"id"`
	Email  string   `json:"email"`
	Name   string   `json:"name"`
	Roles  []string `json:"roles"`
	Groups []string `json:"groups"`
}

// PeersResponse is the paginated peers list.
type PeersResponse struct {
	Data       []PeerUser `json:"data"`
	Total      int        `json:"total"`
	TotalPages int        `json:"totalPages"`
	Page       int        `json:"page"`
	Take       int        `json:"take"`
}

// GroupMember is a user entry returned by the group members endpoint.
type GroupMember struct {
	ID     string   `json:"id"`
	Email  string   `json:"email"`
	Name   string   `json:"name"`
	Roles  []string `json:"roles"`
	Status string   `json:"status"`
}

// GroupMembersResponse is the group members list.
type GroupMembersResponse struct {
	GroupID   string        `json:"groupId"`
	GroupName string        `json:"groupName"`
	Members   []GroupMember `json:"members"`
	Total     int           `json:"total"`
}

// cacheEntry holds an ETag, a cached profile, and its expiry time.
type cacheEntry struct {
	etag      string
	data      *S2sUserProfile
	expiresAt time.Time
}

// AuthS2sClient is the Go implementation of the aib-auth S2S SDK.
// It provides thread-safe OAuth2 token management (Double-Checked Locking),
// TTL+ETag in-memory caching for user profiles, and trace ID relay via context.
type AuthS2sClient struct {
	baseURL      string
	clientID     string
	clientSecret string
	httpClient   *http.Client

	tokenMutex     sync.Mutex
	cachedToken    string
	tokenExpiresAt time.Time

	cacheMutex   sync.RWMutex
	profileCache map[string]*cacheEntry
}

// ProfileTTL is the in-memory cache TTL for user profiles.
const ProfileTTL = 60 * time.Second

// NewClient creates a new AuthS2sClient.
func NewClient(baseURL, clientID, clientSecret string) *AuthS2sClient {
	return &AuthS2sClient{
		baseURL:      baseURL,
		clientID:     clientID,
		clientSecret: clientSecret,
		httpClient:   &http.Client{Timeout: 5 * time.Second},
		profileCache: make(map[string]*cacheEntry),
	}
}

// GetValidToken returns a valid S2S Bearer token, refreshing near expiry (Double-Checked Locking).
func (c *AuthS2sClient) GetValidToken() (string, error) {
	const margin = 10 * time.Second

	if c.cachedToken != "" && time.Now().Add(margin).Before(c.tokenExpiresAt) {
		return c.cachedToken, nil
	}

	c.tokenMutex.Lock()
	defer c.tokenMutex.Unlock()

	if c.cachedToken != "" && time.Now().Add(margin).Before(c.tokenExpiresAt) {
		return c.cachedToken, nil
	}

	body, err := json.Marshal(map[string]string{
		"grant_type":    "client_credentials",
		"client_id":     c.clientID,
		"client_secret": c.clientSecret,
	})
	if err != nil {
		return "", err
	}

	resp, err := c.httpClient.Post(c.baseURL+"/auth/token", "application/json", bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("S2S token request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("S2S token server returned %d: %s", resp.StatusCode, b)
	}

	var tokenResp struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tokenResp); err != nil {
		return "", fmt.Errorf("failed to decode S2S token response: %w", err)
	}

	c.cachedToken = tokenResp.AccessToken
	c.tokenExpiresAt = time.Now().Add(time.Duration(tokenResp.ExpiresIn) * time.Second)
	return c.cachedToken, nil
}

// setHeaders injects the Bearer token and trace IDs (from ctx) into req.
func (c *AuthS2sClient) setHeaders(ctx context.Context, req *http.Request, token string) {
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	if reqID, _ := ctx.Value("x-request-id").(string); reqID != "" {
		req.Header.Set("X-Request-Id", reqID)
		corrID, _ := ctx.Value("x-correlation-id").(string)
		if corrID == "" {
			corrID = reqID
		}
		req.Header.Set("X-Correlation-Id", corrID)
	}
}

// do executes an HTTP request, retrying once with a fresh token on 401/403.
func (c *AuthS2sClient) do(ctx context.Context, method, path string, body []byte) (*http.Response, error) {
	attempt := func() (*http.Response, error) {
		token, err := c.GetValidToken()
		if err != nil {
			return nil, err
		}
		var bodyReader io.Reader
		if body != nil {
			bodyReader = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bodyReader)
		if err != nil {
			return nil, err
		}
		c.setHeaders(ctx, req, token)
		return c.httpClient.Do(req)
	}

	resp, err := attempt()
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		resp.Body.Close()
		c.ClearTokenCache()
		return attempt()
	}
	return resp, nil
}

// checkStatus reads the body and returns an error if the status is not 200.
func checkStatus(resp *http.Response) error {
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("auth-server returned %d: %s", resp.StatusCode, b)
	}
	return nil
}

// GetUserProfile retrieves a user profile with TTL+ETag caching.
func (c *AuthS2sClient) GetUserProfile(ctx context.Context, id string) (*S2sUserProfile, error) {
	c.cacheMutex.RLock()
	cached := c.profileCache[id]
	c.cacheMutex.RUnlock()

	if cached != nil && cached.expiresAt.After(time.Now()) {
		return cached.data, nil
	}

	token, err := c.GetValidToken()
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		fmt.Sprintf("%s/internal/users/%s/profile", c.baseURL, id), nil)
	if err != nil {
		return nil, err
	}
	c.setHeaders(ctx, req, token)
	req.Header.Set("Accept", "application/json")
	if cached != nil && cached.etag != "" {
		req.Header.Set("If-None-Match", cached.etag)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		if cached != nil {
			return cached.data, nil // fail-safe: serve stale on network error
		}
		return nil, fmt.Errorf("profile request failed: %w", err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusNotModified:
		if cached == nil {
			return nil, fmt.Errorf("304 received but no local cache")
		}
		c.cacheMutex.Lock()
		cached.expiresAt = time.Now().Add(ProfileTTL)
		c.cacheMutex.Unlock()
		return cached.data, nil

	case http.StatusOK:
		var profile S2sUserProfile
		if err := json.NewDecoder(resp.Body).Decode(&profile); err != nil {
			return nil, fmt.Errorf("failed to decode profile: %w", err)
		}
		c.cacheMutex.Lock()
		c.profileCache[id] = &cacheEntry{
			etag:      resp.Header.Get("ETag"),
			data:      &profile,
			expiresAt: time.Now().Add(ProfileTTL),
		}
		c.cacheMutex.Unlock()
		return &profile, nil

	default:
		if cached != nil && resp.StatusCode >= 500 {
			return cached.data, nil // fail-safe: serve stale on server error
		}
		b, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("profile request returned %d: %s", resp.StatusCode, b)
	}
}

// GetUserScopes returns the user's active (autoGrant) and elevatable scopes.
func (c *AuthS2sClient) GetUserScopes(ctx context.Context, id string) (*UserScopesResponse, error) {
	resp, err := c.do(ctx, http.MethodGet, "/internal/users/"+id+"/scopes", nil)
	if err != nil {
		return nil, fmt.Errorf("getUserScopes failed: %w", err)
	}
	defer resp.Body.Close()
	if err := checkStatus(resp); err != nil {
		return nil, err
	}
	var result UserScopesResponse
	return &result, json.NewDecoder(resp.Body).Decode(&result)
}

// BatchGetUsers retrieves multiple user profiles in one request (max 100).
func (c *AuthS2sClient) BatchGetUsers(ctx context.Context, ids []string) ([]S2sUserProfile, error) {
	body, err := json.Marshal(map[string][]string{"ids": ids})
	if err != nil {
		return nil, err
	}
	resp, err := c.do(ctx, http.MethodPost, "/internal/users/batch", body)
	if err != nil {
		return nil, fmt.Errorf("batchGetUsers failed: %w", err)
	}
	defer resp.Body.Close()
	if err := checkStatus(resp); err != nil {
		return nil, err
	}
	var result struct {
		Users []S2sUserProfile `json:"users"`
	}
	return result.Users, json.NewDecoder(resp.Body).Decode(&result)
}

// SearchUsers queries users by field filters with pagination. Each result is a full profile.
func (c *AuthS2sClient) SearchUsers(ctx context.Context, params SearchParams) (*SearchResponse, error) {
	q := url.Values{}
	if params.Email != "" {
		q.Set("email", params.Email)
	}
	if params.Role != "" {
		q.Set("role", params.Role)
	}
	if params.Group != "" {
		q.Set("group", params.Group)
	}
	if params.Status != "" {
		q.Set("status", params.Status)
	}
	if params.ProfileKey != "" {
		q.Set("profileKey", params.ProfileKey)
	}
	if params.ProfileValue != "" {
		q.Set("profileValue", params.ProfileValue)
	}
	if params.Page > 0 {
		q.Set("page", strconv.Itoa(params.Page))
	}
	if params.Take > 0 {
		q.Set("take", strconv.Itoa(params.Take))
	}

	path := "/internal/users/search"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}

	resp, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, fmt.Errorf("searchUsers failed: %w", err)
	}
	defer resp.Body.Close()
	if err := checkStatus(resp); err != nil {
		return nil, err
	}
	var result SearchResponse
	return &result, json.NewDecoder(resp.Body).Decode(&result)
}

// GetPeers retrieves users sharing the same group as id. Pass group="" for all groups.
func (c *AuthS2sClient) GetPeers(ctx context.Context, id, group string) (*PeersResponse, error) {
	path := "/internal/users/" + id + "/peers"
	if group != "" {
		path += "?group=" + group
	}
	resp, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, fmt.Errorf("getPeers failed: %w", err)
	}
	defer resp.Body.Close()
	if err := checkStatus(resp); err != nil {
		return nil, err
	}
	var result PeersResponse
	return &result, json.NewDecoder(resp.Body).Decode(&result)
}

// GetGroupMembers retrieves all members of a group.
func (c *AuthS2sClient) GetGroupMembers(ctx context.Context, groupID string) (*GroupMembersResponse, error) {
	resp, err := c.do(ctx, http.MethodGet, "/internal/groups/"+groupID+"/members", nil)
	if err != nil {
		return nil, fmt.Errorf("getGroupMembers failed: %w", err)
	}
	defer resp.Body.Close()
	if err := checkStatus(resp); err != nil {
		return nil, err
	}
	var result GroupMembersResponse
	return &result, json.NewDecoder(resp.Body).Decode(&result)
}

// VerifyOneTimeToken verifies and immediately consumes a one-time token.
func (c *AuthS2sClient) VerifyOneTimeToken(ctx context.Context, token, expectedScope string) (*OttVerifyResponse, error) {
	body, err := json.Marshal(map[string]string{
		"token":         token,
		"expectedScope": expectedScope,
	})
	if err != nil {
		return nil, err
	}
	resp, err := c.do(ctx, http.MethodPost, "/internal/ott/verify", body)
	if err != nil {
		return nil, fmt.Errorf("verifyOTT failed: %w", err)
	}
	defer resp.Body.Close()
	if err := checkStatus(resp); err != nil {
		return nil, err
	}
	var result OttVerifyResponse
	return &result, json.NewDecoder(resp.Body).Decode(&result)
}

// InvalidateUser removes a user's profile from the local cache.
func (c *AuthS2sClient) InvalidateUser(id string) {
	c.cacheMutex.Lock()
	delete(c.profileCache, id)
	c.cacheMutex.Unlock()
}

// ClearTokenCache forces a token refresh on the next request.
func (c *AuthS2sClient) ClearTokenCache() {
	c.tokenMutex.Lock()
	c.cachedToken = ""
	c.tokenExpiresAt = time.Time{}
	c.tokenMutex.Unlock()
}

// InvalidateAllCaches clears both the token cache and all profile caches.
func (c *AuthS2sClient) InvalidateAllCaches() {
	c.ClearTokenCache()
	c.cacheMutex.Lock()
	c.profileCache = make(map[string]*cacheEntry)
	c.cacheMutex.Unlock()
}
