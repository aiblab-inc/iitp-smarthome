package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/shared-go/auth_s2s"
)

// AuthS2SClient handles secure backchannel S2S HTTP requests to auth-server.
// v0.5.0 API Key & HTTP ETag 캐싱 사양을 충족하기 위해, 공통 SDK인 packages/shared-go/auth_s2s 클라이언트를 완벽 연동합니다.
type AuthS2SClient struct {
	sdkClient     *auth_s2s.AuthS2sClient
	httpClient    *http.Client
	authServerURL string
	serviceKey    string
}

// NewAuthS2SClient initializes a new secure server-to-server client based on aib-auth SDK.
func NewAuthS2SClient(authServerURL, serviceKey string) *AuthS2SClient {
	return &AuthS2SClient{
		sdkClient:     auth_s2s.NewClient(authServerURL, serviceKey),
		httpClient:    &http.Client{Timeout: 5 * time.Second},
		authServerURL: authServerURL,
		serviceKey:    serviceKey,
	}
}

// CreateRequest creates an HTTP Request with injected v0.5.0 S2S API Key and traced headers.
// Bearer JWT 토큰은 auth-server에 의해 완전 통제되며, S2S 통신은 Tyk 우회 경로로 X-Service-Key 방식으로만 처리합니다.
func (c *AuthS2SClient) CreateRequest(ctx context.Context, method, urlPath string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, fmt.Sprintf("%s/%s", c.authServerURL, urlPath), body)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Service-Key", c.serviceKey) // S2S API Key 강제 주입

	// Inject Distributed Tracing Headers (Trace ID Relay)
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

// GetUserProfile retrieves user profile with in-memory TTL 60s and If-None-Match ETag 304 conditional cache.
// 모든 실시간 캐시 갱신 및 조건부 HTTP 요청 제어는 수동 구현 대신 사내 Go 공통 SDK가 원자적으로 안전하게 내장 처리합니다.
func (c *AuthS2SClient) GetUserProfile(ctx context.Context, userID string) (json.RawMessage, error) {
	// Call common auth_s2s Go SDK
	profile, err := c.sdkClient.GetUserProfile(userID)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch profile via Go S2S SDK: %w", err)
	}

	// Marshal structural profile to JSON raw message
	profileBytes, err := json.Marshal(profile)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal S2S profile: %w", err)
	}

	// Mirror profile cache directly into Redis (비동기 병렬 전파)
	go c.mirrorToRedis(userID, profileBytes)

	return profileBytes, nil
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

	// Remove from SDK in-memory cache
	c.sdkClient.InvalidateUser(userID)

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

		// Seed SDK in-memory cache as well
		// We do this by triggering manual seed bypass since SDK hides internal cache.
		// S2S Client can bootstrap SDK cache entries by calling getUserProfile locally,
		// but since we are doing batch bootstrap, we just invalidate to let it fetch fresh on demand,
		// or since we mirrored to Redis, the agent will heal perfectly.
		c.sdkClient.InvalidateUser(u.ID)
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
