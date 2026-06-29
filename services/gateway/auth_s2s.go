package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/shared-go/auth_s2s"
	"github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/shared-go/logger"
)

// AuthS2SClient handles secure backchannel S2S requests to auth-server.
// 모든 토큰 캐시·ETag 조건부 캐시·트레이스 릴레이는 공통 Go S2S SDK(auth_s2s)에 일임한다.
type AuthS2SClient struct {
	sdkClient *auth_s2s.AuthS2sClient
	// authServerURL + userHTTP 는 사용자 토큰 대리 호출(④ /auth/ott/issue)용 — S2S가 아니라
	// 사용자 Bearer로 부르는 경로라 SDK(S2S 전용) 밖에서 직접 처리한다(auth.md §2.9).
	authServerURL string
	userHTTP      *http.Client
	// mirrorMu/lastMirrored: GET 비동기 미러와 PUT 동기 미러가 Redis 를 동시에 덮어쓸 때
	// stale overwrite 방지. lastMirrored[userID] = 마지막 미러한 프로파일의 updated_at(서버 권위).
	// 단일 게이트웨이 프로세스가 유일한 mirror writer 라 in-process 가드로 충분(Lua·새 키 불요).
	mirrorMu     sync.Mutex
	lastMirrored map[string]string
}

// NewAuthS2SClient initializes a new secure server-to-server client based on the aib-auth Go S2S SDK.
func NewAuthS2SClient(authServerURL, clientID, clientSecret string) *AuthS2SClient {
	return &AuthS2SClient{
		sdkClient:     auth_s2s.NewClient(authServerURL, clientID, clientSecret),
		authServerURL: strings.TrimRight(authServerURL, "/"),
		userHTTP:      &http.Client{Timeout: 5 * time.Second},
		lastMirrored:  make(map[string]string),
	}
}

// GetUserProfile retrieves user profile with in-memory TTL 60s and If-None-Match ETag 304 conditional cache.
// 모든 실시간 캐시 갱신 및 조건부 HTTP 요청 제어는 수동 구현 대신 사내 Go 공통 SDK가 원자적으로 안전하게 내장 처리합니다.
func (c *AuthS2SClient) GetUserProfile(ctx context.Context, userID string) (json.RawMessage, error) {
	// Call common auth_s2s Go SDK
	profile, err := c.sdkClient.GetUserProfile(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch profile via Go S2S SDK: %w", err)
	}

	// Marshal structural profile to JSON raw message
	profileBytes, err := json.Marshal(profile)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal S2S profile: %w", err)
	}

	// Mirror profile cache directly into Redis (비동기 병렬 전파). GlobalRedis 를 호출 시점에 캡처해
	// detached goroutine 에 넘긴다 — goroutine 이 패키지 글로벌을 나중에 읽으면 (재)구성과 레이스한다.
	go c.mirrorToRedis(GlobalRedis, userID, profileBytes)

	return profileBytes, nil
}

// UpdateUserProfile merges profile_data for a target user over S2S (aib-auth B3 — the
// write pair of GetUserProfile) and write-through mirrors the updated profile into the
// control-net Redis cache before returning. profileData is a partial map: a provided key
// overwrites, a nil value deletes, unspecified keys persist (merge runs server-side).
// Authz (admin:*/self) is the caller route's job — this is a coarse S2S write.
func (c *AuthS2SClient) UpdateUserProfile(ctx context.Context, userID string, profileData map[string]any) (json.RawMessage, error) {
	updated, err := c.sdkClient.UpdateUserProfile(ctx, userID, profileData)
	if err != nil {
		return nil, fmt.Errorf("failed to update profile via Go S2S SDK: %w", err)
	}

	profileBytes, err := json.Marshal(updated)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal updated S2S profile: %w", err)
	}

	// 쓰기 후 SDK GET 캐시(60s TTL)를 무효화 — 이후 GetUserProfile 이 쓰기 이전 stale 프로파일을
	// 반환해 새 stale 미러를 spawn 하는 것을 막는다(read-after-write 정합, SDK guide §3.5).
	c.sdkClient.InvalidateUser(userID)

	// Write-through: reflect the new profile into Redis synchronously so the mirror is
	// consistent with the write before the caller responds (unlike the read path's async mirror).
	c.mirrorToRedis(GlobalRedis, userID, profileBytes)
	return profileBytes, nil
}

// mirrorToRedis serializes profile data and pushes to control network Redis cache.
// Runs both async (read path) and sync (write-through); guards against an unconfigured
// Redis so a nil client degrades to skip-and-log instead of crashing the goroutine.
func (c *AuthS2SClient) mirrorToRedis(rs *RedisService, userID string, rawProfile []byte) {
	if rs == nil || rs.client == nil {
		log.Warn("Redis mirror skipped — control-net Redis not configured", "userID", userID)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	// Extract the profile_data inner node + updated_at(서버 권위 버전) to keep Redis cache streamlined
	var parsed struct {
		ProfileData json.RawMessage `json:"profile_data"`
		UpdatedAt   string          `json:"updated_at"`
	}
	if err := json.Unmarshal(rawProfile, &parsed); err != nil {
		log.Warn("Failed to unmarshal user profile body for Redis mirroring", "userID", userID, "err", err)
		return
	}

	// stale-overwrite 가드: 이미 같거나 더 최신 updated_at 을 미러했으면 skip. GET 비동기 미러가
	// 동시 PUT 의 fresh 미러를 덮어쓰는 레이스 + 쓰기 후에도 60s SDK 캐시가 반환하는 stale GET 을
	// 모두 차단한다(updated_at 은 서버 권위라 stale 데이터는 옛 값을 보유). 락을 HSET 까지 유지해
	// 미러 순서를 직렬화한다(단일 게이트웨이·저빈도라 비용 무시 가능).
	c.mirrorMu.Lock()
	defer c.mirrorMu.Unlock()
	if parsed.UpdatedAt != "" {
		if last, ok := c.lastMirrored[userID]; ok && !profileAtLeastAsNew(parsed.UpdatedAt, last) {
			log.Debug("Redis mirror skipped — not newer than last mirrored",
				"userID", userID, "incoming", parsed.UpdatedAt, "last", last)
			return
		}
	}

	var jsonString string
	if len(parsed.ProfileData) > 0 && string(parsed.ProfileData) != "null" {
		jsonString = string(parsed.ProfileData)
	} else {
		jsonString = "{}"
	}

	err := rs.client.HSet(ctx, "omnihub:state:home:profiles", userID, jsonString).Err()
	if err != nil {
		log.Error("Failed to mirror user profileData into Redis cache state:home:profiles", "userID", userID, "err", err)
	} else {
		log.Debug("Successfully mirrored user profileData to Redis cache", "userID", userID)
		// 미러 성공 시에만 최신 버전 기록 — 실패 시 다음(같은/더 최신) 미러가 재시도하도록 둔다.
		if parsed.UpdatedAt != "" {
			c.lastMirrored[userID] = parsed.UpdatedAt
		}
	}

	// N1: messenger_routing 투영(민감정보 제외) — Messenger 무상태 소비(역색인·아웃바운드·quiet)
	if routing := projectMessengerRouting(parsed.ProfileData); routing != "" {
		if err := rs.client.HSet(ctx, "omnihub:state:home:messenger_routing", userID, routing).Err(); err != nil {
			log.Warn("Failed to mirror messenger_routing projection", "userID", userID, "err", err)
		}
	}
}

// profileAtLeastAsNew reports whether incoming updated_at (RFC3339) is >= last.
// 파싱 불가 시 보수적으로 true 를 반환한다(미러를 막지 않음 — 데이터 가용성 우선).
func profileAtLeastAsNew(incoming, last string) bool {
	ti, err1 := time.Parse(time.RFC3339, incoming)
	tl, err2 := time.Parse(time.RFC3339, last)
	if err1 != nil || err2 != nil {
		return true
	}
	return !ti.Before(tl)
}

// projectMessengerRouting extracts the non-sensitive messenger routing projection from
// aib-auth profileData (redis-keys §2 N1) → {accounts:{telegram,discord}, quiet_start, quiet_end}.
// 메신저 계정은 aib-auth profile definition 의 평탄 스칼라 키 account_telegram·account_discord 로
// 저장되며(다른 필드와 동일 처리, OBJECT fieldType 부재), 여기서 messenger 소비 형태인 nested
// accounts dict 로 조립한다(messenger routing.py 는 accounts.items() 로 (provider,external_id) 색인 — 불변).
// 민감정보는 투영하지 않는다. 추출 대상 부재 시 빈 문자열(투영 생략).
func projectMessengerRouting(profileData json.RawMessage) string {
	if len(profileData) == 0 || string(profileData) == "null" {
		return ""
	}
	var pd struct {
		AccountTelegram string `json:"account_telegram"`
		AccountDiscord  string `json:"account_discord"`
		QuietStart      any    `json:"quiet_start"`
		QuietEnd        any    `json:"quiet_end"`
	}
	if err := json.Unmarshal(profileData, &pd); err != nil {
		return ""
	}
	// provider 식별자는 messenger 인바운드 lookup 과 정확히 일치해야 한다(routing.py provider 키).
	accounts := map[string]any{}
	if pd.AccountTelegram != "" {
		accounts["telegram"] = pd.AccountTelegram
	}
	if pd.AccountDiscord != "" {
		accounts["discord"] = pd.AccountDiscord
	}
	if len(accounts) == 0 && pd.QuietStart == nil && pd.QuietEnd == nil {
		return "" // 메신저 연동·quiet 정보 없음 — 투영 생략(bootstrap_test 가드)
	}
	proj := map[string]any{}
	if len(accounts) > 0 {
		proj["accounts"] = accounts
	}
	if pd.QuietStart != nil {
		proj["quiet_start"] = pd.QuietStart
	}
	if pd.QuietEnd != nil {
		proj["quiet_end"] = pd.QuietEnd
	}
	b, err := json.Marshal(proj)
	if err != nil {
		return ""
	}
	return string(b)
}

// VerifyOneTimeToken verifies WebSocket OTT ticket over secure S2S (auth.md §2.1 G5/N8 단일콜).
// verify가 name + user_scopes(active)를 직접 반환하므로 별도 getUserScopes 호출이 불요하다.
// roles[]는 인가에 쓰지 않는다(scope 기반).
func (c *AuthS2SClient) VerifyOneTimeToken(ctx context.Context, ticket string) (id, name string, scopes []string, err error) {
	res, err := c.sdkClient.VerifyOneTimeToken(ctx, ticket, "tmp:auth:ws:execute")
	if err != nil {
		return "", "", nil, err
	}
	if !res.Active || res.User == nil {
		return "", "", nil, fmt.Errorf("OTT token is inactive or expired")
	}
	return res.User.ID, res.User.Name, res.UserScopes, nil
}

// Member is the minimal household-roster projection exposed to the wallpad name picker
// (D26 #5): id + name ONLY. Email·roles·groups·profile_data 등 PII는 투영하지 않는다.
type Member struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ListMembers returns the household member roster ({id,name}만) for the wallpad name picker
// (auth.md §2.9, D26 #5). 단일 세대 전제(project_aib_auth_single_household)이므로 무필터
// SearchUsers = 전체 거주자이며 take 상한은 50이다. PII(email·profile_data)는 절대 투영하지 않는다.
func (c *AuthS2SClient) ListMembers(ctx context.Context) ([]Member, error) {
	res, err := c.sdkClient.SearchUsers(ctx, auth_s2s.SearchParams{Take: 50})
	if err != nil {
		return nil, fmt.Errorf("failed to list household members via Go S2S SDK: %w", err)
	}
	// (b) status 게이트 — DELETED 익명화 묘비는 선택기에서 제외(D19 §7 "멤버선택 UI" 불변식).
	live := filterLiveProfiles(res.Data)
	members := make([]Member, 0, len(live))
	for _, u := range live {
		members = append(members, Member{ID: u.ID, Name: u.Name})
	}
	return members, nil
}

// wsOTTScope is the one-time-token scope for in-band WebSocket authentication (auth.md §2.1/§2.9).
const wsOTTScope = "tmp:auth:ws:execute"

// IssueChatAuthOTT runs the wallpad PIN delegation → WS OTT exchange (auth.md §2.9 ③④, D26 #4):
//
//	③ IssuePinToken(gateway-s2s S2S) mints a short-lived UserAccessToken in the TARGET user's
//	   name (PIN server-verified, no retry — lockout 보호).
//	④ that PIN token (as a user Bearer) issues a tmp:auth:ws:execute OTT.
//
// The PIN token never leaves this method — it is used only to mint the OTT and discarded here
// (never returned to the wallpad, never cached, §2.9 ephemeral PIN-identity). Only the OTT escapes.
// PIN-domain failures (invalid_pin / pin_locked / pin_not_set / …) surface as *auth_s2s.S2sError
// so the caller can propagate the stable code; the wallpad must NOT retry.
func (c *AuthS2SClient) IssueChatAuthOTT(ctx context.Context, userID, pin string) (string, error) {
	pinResp, err := c.sdkClient.IssuePinToken(ctx, userID, pin)
	if err != nil {
		return "", err // *S2sError on PIN-domain errors — caller maps Code/StatusCode
	}
	return c.issueWSOTT(ctx, pinResp.AccessToken)
}

// issueWSOTT mints a WS OTT (scope tmp:auth:ws:execute, UUID, 60s) by calling auth-server's
// user-authenticated POST /auth/ott/issue with the supplied user Bearer (auth.md §2.9 ④). This
// is NOT an S2S call — it acts AS the user via their token — so it lives outside the S2S SDK.
func (c *AuthS2SClient) issueWSOTT(ctx context.Context, userBearer string) (string, error) {
	body, _ := json.Marshal(map[string]any{
		"scope":       wsOTTScope,
		"token_type":  "UUID",
		"ttl_seconds": 60,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.authServerURL+"/auth/ott/issue", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+userBearer)
	injectTrace(ctx, req)

	resp, err := c.userHTTP.Do(req)
	if err != nil {
		return "", fmt.Errorf("OTT issue request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("OTT issue failed: status %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	var out struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", fmt.Errorf("failed to decode OTT issue response: %w", err)
	}
	if out.Token == "" {
		return "", fmt.Errorf("OTT issue returned empty token")
	}
	return out.Token, nil
}

// ListMemberProfiles returns every household member's FULL profile for the admin caregiver
// list (svc-gateway.md 프로필 — 전 세대원, D26 #6). 단일 세대 전제라 무필터 SearchUsers =
// 전원(take≤50). admin:* 게이트는 호출 라우트의 책임(여기선 coarse). 멤버 로스터(#5)와 달리
// 이건 admin 전용이라 profile_data 포함 전체를 반환한다.
func (c *AuthS2SClient) ListMemberProfiles(ctx context.Context) ([]auth_s2s.S2sUserProfile, error) {
	res, err := c.sdkClient.SearchUsers(ctx, auth_s2s.SearchParams{Take: 50})
	if err != nil {
		return nil, fmt.Errorf("failed to list member profiles via Go S2S SDK: %w", err)
	}
	return filterLiveProfiles(res.Data), nil
}

// statusDeleted is aib-auth's soft-delete tombstone status (UserStatusDeleted). M7 delete
// (admin.deleteUser) anonymizes in place — the row persists with this status.
const statusDeleted = "DELETED"

// filterLiveProfiles drops anonymized DELETED tombstones from a SearchUsers result, the (b)
// re-mirror/roster status gate (svc-gateway §299, DESIGN D19 §7). aib-auth's SearchUsers/ListUsers
// do NOT filter by status (WHERE-less Find), so soft-deleted members would otherwise resurrect
// in state:home:profiles and the admin roster as `deleted-{id}@deleted` ghosts. Denylist (drop
// only DELETED) — non-DELETED including empty/unknown status is retained to avoid hiding live
// members on a status-absent response.
func filterLiveProfiles(in []auth_s2s.S2sUserProfile) []auth_s2s.S2sUserProfile {
	out := make([]auth_s2s.S2sUserProfile, 0, len(in))
	for _, u := range in {
		if u.Status == statusDeleted {
			continue
		}
		out = append(out, u)
	}
	return out
}

// injectTrace relays the dual trace IDs from the canonical logger context onto a non-S2S
// outbound request (auth.md §2.1 — X-Correlation-Id 누락 시 X-Request-Id 폴백). The S2S SDK
// does this for backchannel calls; these are the gateway's own user-token / keyless calls.
func injectTrace(ctx context.Context, req *http.Request) {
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

// IsBootstrapped queries aib-auth's keyless GET /setup/status → {bootstrapped} (D19 §4 admin
// signal, D26 #7). No S2S token — this is the public setup probe (admin role member exists).
func (c *AuthS2SClient) IsBootstrapped(ctx context.Context) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.authServerURL+"/setup/status", nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Accept", "application/json")
	injectTrace(ctx, req)

	resp, err := c.userHTTP.Do(req)
	if err != nil {
		return false, fmt.Errorf("setup status request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("setup status returned %d", resp.StatusCode)
	}
	var out struct {
		Bootstrapped bool `json:"bootstrapped"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return false, fmt.Errorf("failed to decode setup status: %w", err)
	}
	return out.Bootstrapped, nil
}

// VerifyServiceToken locally verifies an inbound service (client_credentials) token per
// s2s_manual_integration_guide §5 and returns its identity claims (auth.md §2.1 ④[B]).
// keyless WS는 Tyk 우회 경로(헤더 주입 없음)라 Gateway가 in-band client 토큰을 스스로 무상태
// 검증한다 — JWKS·alg pin·sig·iss·aud·exp·typ·role 전부 SDK가 fail-closed로 처리한다.
func (c *AuthS2SClient) VerifyServiceToken(ctx context.Context, token string) (*auth_s2s.ServiceTokenClaims, error) {
	return c.sdkClient.VerifyServiceToken(ctx, token)
}

// BootstrapProfiles scans auth-server users list and populates Redis profiles cache at boot time
func (c *AuthS2SClient) BootstrapProfiles(ctx context.Context) error {
	res, err := c.sdkClient.SearchUsers(ctx, auth_s2s.SearchParams{Take: 50})
	if err != nil {
		return fmt.Errorf("bootstrap search users failed: %w", err)
	}

	pipe := GlobalRedis.client.Pipeline()
	count := 0
	// (b) status 게이트 — DELETED 익명화 묘비는 재미러하지 않는다(부활 차단, svc-gateway §299).
	for _, u := range filterLiveProfiles(res.Data) {
		pdBytes := []byte("{}")
		if len(u.ProfileData) > 0 {
			if b, err := json.Marshal(u.ProfileData); err == nil {
				pdBytes = b
			}
		}
		// L5 — profiles + messenger_routing 동시 투영(mirrorToRedis 와 동형). 과거엔 profiles 만
		// 적재해 redis 재시작 후 messenger_routing 이 비어 라우팅이 깨졌다.
		mirrorProfileToPipe(ctx, pipe, u.ID, pdBytes)
		count++

		// Seed SDK in-memory cache as well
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

// mirrorProfileToPipe 는 한 유저의 profileData 투영(profiles + messenger_routing)을 redis
// 파이프라인에 적재한다. mirrorToRedis(write-through)와 동형 — BootstrapProfiles(전체 재미러,
// X2 콜드스타트)가 messenger_routing 투영을 빠뜨려 redis 재시작 후 텔레그램/디스코드 라우팅이
// 다음 프로필 PUT 까지 깨지던 L5 회귀를 차단한다(파생 투영 단일 정본).
func mirrorProfileToPipe(ctx context.Context, pipe redis.Pipeliner, userID string, profileData []byte) {
	jsonString := "{}"
	if len(profileData) > 0 && string(profileData) != "null" {
		jsonString = string(profileData)
	}
	pipe.HSet(ctx, "omnihub:state:home:profiles", userID, jsonString)
	// N1: messenger_routing 투영(계정·quiet 부재 시 빈 문자열 → 생략) — mirrorToRedis 와 동일.
	if routing := projectMessengerRouting(json.RawMessage(profileData)); routing != "" {
		pipe.HSet(ctx, "omnihub:state:home:messenger_routing", userID, routing)
	}
}
