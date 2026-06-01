package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"
)

// ProfileCacheEntry represents an in-memory cache entry for user profiles
type ProfileCacheEntry struct {
	Etag      string
	Data      json.RawMessage
	ExpiresAt time.Time
}

// AuthS2SClient handles secure backchannel S2S HTTP requests to auth-server
type AuthS2SClient struct {
	httpClient   *http.Client
	authServerURL string
	clientID     string
	clientSecret string

	// Thread-safe OAuth2 Token Management
	tokenMutex     sync.Mutex
	cachedToken    string
	tokenExpiresAt time.Time

	// Thread-safe ETag Caching
	cacheMutex   sync.RWMutex
	profileCache map[string]*ProfileCacheEntry
}

// NewAuthS2SClient initializes a new secure server-to-server client
func NewAuthS2SClient(authServerURL, clientID, clientSecret string) *AuthS2SClient {
	return &AuthS2SClient{
		httpClient: &http.Client{
			Timeout: 10 * time.Second,
		},
		authServerURL: authServerURL,
		clientID:     clientID,
		clientSecret: clientSecret,
		profileCache: make(map[string]*ProfileCacheEntry),
	}
}

// GetValidToken retrieves a valid OAuth2 S2S Bearer token, automatically refreshing if expired (Double-Checked Locking)
func (c *AuthS2SClient) GetValidToken() (string, error) {
	margin := 10 * time.Second
	now := time.Now()

	// Short-circuit check without lock
	if c.cachedToken != "" && now.Add(margin).Before(c.tokenExpiresAt) {
		return c.cachedToken, nil
	}

	c.tokenMutex.Lock()
	defer c.tokenMutex.Unlock()

	// Double-checked locking
	if c.cachedToken != "" && now.Add(margin).Before(c.tokenExpiresAt) {
		return c.cachedToken, nil
	}

	log.Info("S2S Access Token expired or missing. Fetching a new one via Client Credentials flow.")

	reqBody, err := json.Marshal(map[string]string{
		"grant_type":    "client_credentials",
		"client_id":     c.clientID,
		"client_secret": c.clientSecret,
	})
	if err != nil {
		return "", err
	}

	resp, err := c.httpClient.Post(fmt.Sprintf("%s/api/auth/token", c.authServerURL), "application/json", bytes.NewBuffer(reqBody))
	if err != nil {
		return "", fmt.Errorf("S2S Token request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("S2S Token returned non-200 status [%d]: %s", resp.StatusCode, string(body))
	}

	var res struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"` // seconds
	}
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return "", err
	}

	c.cachedToken = res.AccessToken
	c.tokenExpiresAt = time.Now().Add(time.Duration(res.ExpiresIn) * time.Second)

	log.Info("Successfully acquired fresh S2S Bearer token", "expires_in", res.ExpiresIn)
	return c.cachedToken, nil
}

// CreateRequest creates an HTTP Request with injected Bearer Token and traced headers
func (c *AuthS2SClient) CreateRequest(ctx context.Context, method, urlPath string, body io.Reader) (*http.Request, error) {
	token, err := c.GetValidToken()
	if err != nil {
		return nil, fmt.Errorf("failed to retrieve S2S token: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, method, fmt.Sprintf("%s/%s", c.authServerURL, urlPath), body)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", fmt.Sprintf("Bearer %s", token))

	// Inject Distributed Tracing Headers (Trace ID Relay)
	// These are fetched from standard context if bound by Tyk incoming handlers
	if reqID, ok := ctx.Value("x-request-id").(string); ok && reqID != "" {
		req.Header.Set("X-Request-Id", reqID)
		corrID, _ := ctx.Value("x-correlation-id").(string)
		if corrID == "" {
			corrID = reqID
		}
		req.Header.Set("X-Correlation-Id", corrID)
	}

	return req, nil
}

// GetUserProfile retrieves user profile with in-memory TTL 60s and If-None-Match ETag 304 conditional cache
func (c *AuthS2SClient) GetUserProfile(ctx context.Context, userID string) (json.RawMessage, error) {
	now := time.Now()

	c.cacheMutex.RLock()
	cached, exists := c.profileCache[userID]
	if exists && now.Before(cached.ExpiresAt) {
		c.cacheMutex.RUnlock()
		return cached.Data, nil
	}
	c.cacheMutex.RUnlock()

	req, err := c.CreateRequest(ctx, http.MethodGet, fmt.Sprintf("api/auth/internal/users/%s/profile", userID), nil)
	if err != nil {
		return nil, err
	}

	if exists && cached.Etag != "" {
		req.Header.Set("If-None-Match", cached.Etag)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified && exists {
		// HTTP 304: Extend TTL by 60s and return cached memory clone
		c.cacheMutex.Lock()
		cached.ExpiresAt = time.Now().Add(60 * time.Second)
		c.cacheMutex.Unlock()
		return cached.Data, nil
	}

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("GET profile returned non-OK status [%d]: %s", resp.StatusCode, string(body))
	}

	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	newEtag := resp.Header.Get("ETag")

	c.cacheMutex.Lock()
	c.profileCache[userID] = &ProfileCacheEntry{
		Etag:      newEtag,
		Data:      bodyBytes,
		ExpiresAt: time.Now().Add(60 * time.Second),
	}
	c.cacheMutex.Unlock()

	// Mirror profile cache directly into Redis omnihub:profiles
	go c.mirrorToRedis(userID, bodyBytes)

	return bodyBytes, nil
}

// mirrorToRedis serializes profile data and pushes to control network Redis cache
func (c *AuthS2SClient) mirrorToRedis(userID string, rawProfile []byte) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	// Extract the profileData inner node to keep Redis cache streamlined
	var parsed struct {
		ProfileData json.RawMessage `json:"profileData"`
	}
	if err := json.Unmarshal(rawProfile, &parsed); err != nil {
		log.Warn("Failed to unmarshal user profile body for Redis mirroring", "userID", userID, "err", err)
		return
	}

	var jsonString string
	if len(parsed.ProfileData) > 0 && string(parsed.ProfileData) != "null" {
		jsonString = string(parsed.ProfileData)
	} else {
		jsonString = "{}"
	}

	err := GlobalRedis.client.HSet(ctx, "omnihub:profiles", userID, jsonString).Err()
	if err != nil {
		log.Error("Failed to mirror user profileData into Redis cache omnihub:profiles", "userID", userID, "err", err)
	} else {
		log.Info("Successfully mirrored user profileData to Redis cache", "userID", userID)
	}
}

// RevokeUserSessions invokes backchannel S2S token revocation (D9 Session Killswitch)
func (c *AuthS2SClient) RevokeUserSessions(ctx context.Context, userID string) error {
	reqBody, err := json.Marshal(map[string]string{
		"userId": userID,
	})
	if err != nil {
		return err
	}

	req, err := c.CreateRequest(ctx, http.MethodPost, "api/auth/internal/token/revoke", bytes.NewBuffer(reqBody))
	if err != nil {
		return err
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("POST revoke returned status [%d]: %s", resp.StatusCode, string(body))
	}

	// Remove from in-memory cache
	c.cacheMutex.Lock()
	delete(c.profileCache, userID)
	c.cacheMutex.Unlock()

	// Remove from Redis cache
	go func() {
		rCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = GlobalRedis.client.HDel(rCtx, "omnihub:profiles", userID).Err()
	}()

	return nil
}

// VerifyOneTimeToken verifies WebSocket OTT ticket over secure S2S (D9 WebSocket OTT verify)
func (c *AuthS2SClient) VerifyOneTimeToken(ctx context.Context, ticket string) (string, string, error) {
	reqBody, err := json.Marshal(map[string]string{
		"token":         ticket,
		"expectedScope": "websocket_handshake",
	})
	if err != nil {
		return "", "", err
	}

	req, err := c.CreateRequest(ctx, http.MethodPost, "api/auth/ott/internal/verify", bytes.NewBuffer(reqBody))
	if err != nil {
		return "", "", err
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return "", "", fmt.Errorf("OTT verify returned status [%d]: %s", resp.StatusCode, string(body))
	}

	var res struct {
		Active bool `json:"active"`
		User   struct {
			ID   string `json:"id"`
			Role string `json:"role"`
		} `json:"user"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return "", "", err
	}

	if !res.Active {
		return "", "", fmt.Errorf("OTT token is inactive or expired")
	}

	return res.User.ID, res.User.Role, nil
}

// BootstrapProfiles scans auth-server users list and populates Redis profiles cache at boot time
func (c *AuthS2SClient) BootstrapProfiles(ctx context.Context) error {
	req, err := c.CreateRequest(ctx, http.MethodGet, "api/auth/internal/users/search?take=50", nil)
	if err != nil {
		return err
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("search users returned non-200 status [%d]: %s", resp.StatusCode, string(body))
	}

	var res struct {
		Data []struct {
			ID          string          `json:"id"`
			Email       string          `json:"email"`
			ProfileData json.RawMessage `json:"profileData"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return err
	}

	pipe := GlobalRedis.client.Pipeline()
	count := 0
	for _, u := range res.Data {
		var jsonString string
		if len(u.ProfileData) > 0 && string(u.ProfileData) != "null" {
			jsonString = string(u.ProfileData)
		} else {
			jsonString = "{}"
		}
		pipe.HSet(ctx, "omnihub:profiles", u.ID, jsonString)
		count++

		// Seed in-memory cache as well
		fullBody, _ := json.Marshal(u)
		c.cacheMutex.Lock()
		c.profileCache[u.ID] = &ProfileCacheEntry{
			Etag:      computeETag(fullBody),
			Data:      fullBody,
			ExpiresAt: time.Now().Add(60 * time.Second),
		}
		c.cacheMutex.Unlock()
	}

	if count > 0 {
		_, err := pipe.Exec(ctx)
		if err != nil {
			return fmt.Errorf("failed to execute Redis pipeline for bootstrap profiles: %w", err)
		}
		log.Info("Successfully bootstrapped user profiles cache in Redis", "count", count)
	} else {
		log.Info("No user profiles found to bootstrap in Redis")
	}

	return nil
}
