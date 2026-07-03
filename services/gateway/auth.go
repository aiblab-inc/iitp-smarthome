package main

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// authenticate extracts and verifies authorization tokens/headers injected by Tyk Gateway (auth.md)
func (s *GatewayServer) authenticate(r *http.Request) (*UserSession, error) {
	// 월패드 baseline 신원-매핑 (auth.md §2.1, D26 #2):
	// service 토큰만 role(단수) 클레임을 가지며 그 값은 SERVICE다(사용자 토큰은 roles 복수 →
	// X-User-Role 빈 값, token.go:248 vs :509). 따라서 X-User-Role=="SERVICE"는 service 토큰
	// 판별자이고, 그 중 client_id가 월패드일 때만 omnihub:resident 기기 세션으로 매핑한다(user=null).
	// service 토큰엔 scope 클레임이 없으므로 scope는 코드가 합성(coarse). critical·admin은 미포함
	// → 공용 월패드 구조적 제외 불변식(§9) 자동 충족.
	if r.Header.Get("X-User-Role") == "SERVICE" {
		clientID := r.Header.Get("X-Client-Id")
		if clientID == GlobalConfig.WallpadS2SClientID {
			return &UserSession{
				Scopes:    []string{"omnihub:resident"},
				IsWallpad: true,
			}, nil
		}
		// SERVICE이지만 월패드가 아닌 토큰(타 service 클라이언트)은 공개 경로 신원이 없다 → 거부(fail-closed).
		return nil, fmt.Errorf("unauthorized: non-wallpad SERVICE token on public path (client_id=%q)", clientID)
	}

	userID := r.Header.Get("X-User-Id")
	userEmail := r.Header.Get("X-User-Email")
	userName := r.Header.Get("X-User-Name") // Optional name if resolved by Tyk

	// Tyk-injected identity headers (mandatory path — all requests must pass through Tyk).
	// 인가는 X-User-Scopes 단일근거이므로 role 헤더는 신원 판정에 쓰지 않는다(사용자 경로).
	if userID != "" {
		return &UserSession{
			ID:     userID,
			Name:   userName,
			Email:  userEmail,
			Groups: parseTykHeaderList(r.Header.Get("X-User-Groups")),
			Scopes: parseScopeHeader(r.Header.Get("X-User-Scopes")),
		}, nil
	}

	return nil, fmt.Errorf("unauthorized: missing Tyk-injected identity headers")
}

// authorize gates a request on a single required scope (auth.md §2.5 — X-User-Scopes 단일근거).
// 모델 A 2계층 (D23-2 G1): 일반 작업=omnihub:resident / 물리·파괴적 소수=omnihub:critical.
// omnihub-residents 그룹은 게이팅에 쓰지 않는다(파싱만). requiredScope 보유 여부만 판단한다.
func (s *GatewayServer) authorize(w http.ResponseWriter, r *http.Request, requiredScope string) (*UserSession, bool) {
	session, err := s.authenticate(r)
	if err != nil {
		log.Error("Authentication failed", "err", err)
		http.Error(w, "401 Unauthorized: Identity validation failed", http.StatusUnauthorized)
		return nil, false
	}

	if !containsString(session.Scopes, requiredScope) {
		log.Warn("Authorization denied: insufficient scope", "user", session.ID, "required", requiredScope)
		// RFC 9470/6750 step-up 챌린지 — critical 만 elevatable(PASSWORD/MFA/PASSKEY). 클라(aib-auth SDK
		// fetchWithStepUp)가 이 헤더를 읽어 onStepUp→elevate→재시도를 자동 수행한다. resident 등 baseline
		// 결여는 승격 대상이 아니므로(거주자 자체가 아님) 챌린지를 보내지 않는다.
		if requiredScope == "omnihub:critical" {
			w.Header().Set("WWW-Authenticate", `Bearer error="insufficient_scope", scope="omnihub:critical"`)
		}
		http.Error(w, "403 Forbidden: insufficient scope", http.StatusForbidden)
		return nil, false
	}

	return session, true
}

// resolveWSToken resolves an in-band WS auth token to a session (auth.md §2.1 ④). keyless WS는
// Tyk 우회 경로(헤더 주입 없음)라 두 종류를 Gateway가 직접 판별·검증한다:
//   - [A] OTT(UUID, 0 dots) → S2S VerifyOneTimeToken → 실사용자 세션.
//   - [B] client JWT(2 dots) → 로컬 VerifyServiceToken(§5 fail-closed) + client_id==월패드 확인
//     → omnihub:resident 기기 세션(user=null). service 토큰엔 scope 클레임이 없어 scope는 합성 상수.
func (s *GatewayServer) resolveWSToken(ctx context.Context, token string) (*wsSession, error) {
	if looksLikeJWT(token) {
		claims, err := s.s2sClient.VerifyServiceToken(ctx, token)
		if err != nil {
			return nil, fmt.Errorf("service token verification failed: %w", err)
		}
		if claims.ClientID != GlobalConfig.WallpadS2SClientID {
			return nil, fmt.Errorf("non-wallpad service token on WS (client_id=%q)", claims.ClientID)
		}
		return &wsSession{id: claims.ClientID, scopes: []string{"omnihub:resident"}, isWallpad: true}, nil
	}
	id, name, scopes, err := s.s2sClient.VerifyOneTimeToken(ctx, token)
	if err != nil {
		return nil, err
	}
	return &wsSession{id: id, name: name, scopes: scopes}, nil
}

// parseTykHeaderList decodes a Tyk-injected JWT *array* claim header (X-User-Groups,
// carrying `groups`). aib-auth keeps groups/roles as arrays (RFC 9068 §7.2.1 / SCIM), and
// Tyk renders an array claim via `$tyk_context.jwt_claims_<name>` as a COMMA-joined,
// URL-ENCODED string — NOT a JSON array. Captured live from tykio/tyk-gateway:v5.8.14:
//
//	groups ["omnihub-residents"] -> "omnihub-residents"
//	groups ["a:b","c:d"]         -> "a%3Ab,c%3Ad"
//
// Split on comma first, then URL-decode each token (decode-first would mis-split on
// an encoded %2C). The current group vocabulary contains no embedded commas.
// This is the array-claim wire contract (auth.md §2.5).
//
// NOTE: scopes do NOT use this path. As of aib-auth v0.15.0 the `scope` claim is a
// single space-separated string (RFC 8693 §4.2), parsed by parseScopeHeader.
func parseTykHeaderList(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		decoded, err := url.QueryUnescape(p)
		if err != nil {
			continue // malformed % sequence — fail-closed, drop the token
		}
		decoded = strings.TrimSpace(decoded)
		if decoded != "" {
			out = append(out, decoded)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// parseScopeHeader decodes the Tyk-injected X-User-Scopes header, carrying the JWT
// `scope` claim. As of aib-auth v0.15.0 this is a singular, SPACE-separated, VERBATIM
// string (RFC 9068 §2.2.3.2 / RFC 8693 §4.2 / RFC 6749 §3.3) — not an array. Tyk passes
// a string claim through with NO URL-encoding, so this splits on whitespace and does NOT
// URL-decode (decoding would corrupt a literal % a scope might contain). System
// scope-tokens carry no embedded spaces, so strings.Fields is exact. (auth.md §2.5)
//
//	scope "admin:* omnihub:resident" -> "admin:* omnihub:resident" -> ["admin:*","omnihub:resident"]
func parseScopeHeader(s string) []string {
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return nil
	}
	return fields
}

// looksLikeJWT discriminates an in-band WS auth token: a compact JWS (월패드 client 토큰, ④[B])
// has exactly two dots, whereas an OTT (token_type:"UUID", ④[A]) has none. auth.md §2.1.
func looksLikeJWT(token string) bool {
	return strings.Count(token, ".") == 2
}

func containsString(slice []string, s string) bool {
	return slices.Contains(slice, s)
}

type UserSession struct {
	ID        string
	Name      string
	Email     string
	Groups    []string // aib-auth JWT "groups" claim (파싱만 — 인가 미사용)
	Scopes    []string // aib-auth JWT "scopes" claim — 인가 단일근거 (auth.md §2.5)
	IsWallpad bool     // 월패드 기기 신원-매핑 세션 (user=null, scopes 합성). auth.md §2.1, D26 #2
}

// wsSession is the resolved identity of an in-band WS auth token.
type wsSession struct {
	id        string
	name      string
	scopes    []string
	isWallpad bool // 월패드 baseline 기기 세션(user=null, scope 합성). chat 불가(PIN 위임 필요).
}
