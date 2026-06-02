package auth_s2s

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"
)

// S2sUserProfile represents the user profile returned by the aib-auth S2S API.
type S2sUserProfile struct {
	ID          string                 `json:"id"`
	Email       string                 `json:"email"`
	Name        string                 `json:"name"`
	Role        string                 `json:"role"`
	Status      string                 `json:"status"`
	Groups      []string               `json:"groups"`
	ProfileData map[string]interface{} `json:"profileData"`
	UpdatedAt   string                 `json:"updatedAt"`
}

// cacheEntry caches the ETag, profile data, and expiration time.
type cacheEntry struct {
	etag      string
	data      *S2sUserProfile
	expiresAt time.Time
}

// AuthS2sClient is the Go implementation of the aib-auth Server-to-Server SDK client.
// It includes HTTP ETag and TTL in-memory caching layers with thread safety.
type AuthS2sClient struct {
	baseURL      string
	serviceKey   string
	httpClient   *http.Client
	profileCache map[string]*cacheEntry
	cacheMutex   sync.RWMutex
}

const (
	// ProfileTTL is the in-memory cache TTL (60 seconds)
	ProfileTTL = 60 * time.Second
)

// NewClient initializes a new AuthS2sClient with the specified base URL and S2S API key (service key).
func NewClient(baseURL, serviceKey string) *AuthS2sClient {
	return &AuthS2sClient{
		baseURL:      baseURL,
		serviceKey:   serviceKey,
		httpClient:   &http.Client{Timeout: 5 * time.Second},
		profileCache: make(map[string]*cacheEntry),
	}
}

// GetUserProfile retrieves a single user profile including profileData and groups.
// Features:
// 1. Thread-safe in-memory caching
// 2. TTL (60s) immediate cache return (Zero network call)
// 3. Conditional GET with ETag (If-None-Match) after TTL expiration
// 4. Zero-copy reuse on 304 Not Modified (extending life by 60s)
func (c *AuthS2sClient) GetUserProfile(id string) (*S2sUserProfile, error) {
	// 1. Read-lock to check memory cache
	c.cacheMutex.RLock()
	cached, exists := c.profileCache[id]
	c.cacheMutex.RUnlock()

	var etagHeader string
	if exists && cached != nil {
		// TTL 이내인 경우 바로 반환 (네트워크 호출 없음)
		if cached.expiresAt.After(time.Now()) {
			return cached.data, nil
		}
		// TTL 초과 시 조건부 GET을 위한 ETag 확보
		etagHeader = cached.etag
	}

	// 2. HTTP Request 조립
	url := fmt.Sprintf("%s/api/auth/internal/users/%s/profile", c.baseURL, id)
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create http request: %w", err)
	}

	// S2S 인증 헤더 주입 (X-Service-Key)
	req.Header.Set("X-Service-Key", c.serviceKey)
	req.Header.Set("Accept", "application/json")

	// ETag가 있으면 If-None-Match 주입
	if etagHeader != "" {
		req.Header.Set("If-None-Match", etagHeader)
	}

	// 3. HTTP Request 실행
	resp, err := c.httpClient.Do(req)
	if err != nil {
		// Fail-Safe: 네트워크 에러 시 기존 만료된 캐시가 있다면 재활용하여 생존 보장
		if exists && cached != nil {
			return cached.data, nil
		}
		return nil, fmt.Errorf("auth-server backchannel network error: %w", err)
	}
	defer resp.Body.Close()

	// 4. HTTP Response 핸들링
	// 304 Not Modified: 기존 캐시 수명을 60초 연장하여 사용
	if resp.StatusCode == http.StatusNotModified {
		if exists && cached != nil {
			c.cacheMutex.Lock()
			cached.expiresAt = time.Now().Add(ProfileTTL)
			c.cacheMutex.Unlock()
			return cached.data, nil
		}
		return nil, fmt.Errorf("auth-server returned 304 but no local cache exists")
	}

	// 200 OK 이외의 에러 코드 응답 처리
	if resp.StatusCode != http.StatusOK {
		// Fail-Safe: 5xx 서버 장애 시 기존 만료된 캐시가 있다면 재활용하여 장애 격리
		if exists && cached != nil && resp.StatusCode >= 500 {
			return cached.data, nil
		}
		bodyBytes, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("auth-server returned error status %d: %s", resp.StatusCode, string(bodyBytes))
	}

	// 200 OK: 응답 바디 파싱 및 캐시 저장
	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response body: %w", err)
	}

	var profile S2sUserProfile
	if err := json.Unmarshal(bodyBytes, &profile); err != nil {
		return nil, fmt.Errorf("failed to decode user profile JSON: %w", err)
	}

	// Response 헤더에서 ETag 추출
	respEtag := resp.Header.Get("ETag")

	// 5. Write-lock을 사용하여 캐시 동기 갱신
	c.cacheMutex.Lock()
	c.profileCache[id] = &cacheEntry{
		etag:      respEtag,
		data:      &profile,
		expiresAt: time.Now().Add(ProfileTTL),
	}
	c.cacheMutex.Unlock()

	return &profile, nil
}

// InvalidateUser purges the user cache locally when service updates user profile.
func (c *AuthS2sClient) InvalidateUser(id string) {
	c.cacheMutex.Lock()
	delete(c.profileCache, id)
	c.cacheMutex.Unlock()
}
