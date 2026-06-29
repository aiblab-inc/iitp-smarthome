// 월패드 client 토큰 브로커(auth.md §2.1, 2026-06-30). 키리스·신뢰 네트워크 게이트.
// 브라우저는 secret 미보유 → Gateway 가 서버측 WALLPAD_S2S_CLIENT_SECRET 으로 client_credentials 대행,
// 결과 client JWT 만 반환(진짜 wallpad-s2s JWT → 이후 REST 신원-매핑·WS VerifyServiceToken
// 검증 경로 무변경, D26 #2·#3). 자격 교환은 공통 S2S SDK getToken 과 동형(POST /auth/token,
// JSON {grant_type,client_id,client_secret}) — gateway-s2s 가 아니라 월패드 client 자격이라
// SDK(gateway-s2s 바인딩) 밖에서 직접 호출한다.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"
)

// bootstrapHTTP 는 client_credentials 대행 전용 HTTP 클라이언트(짧은 타임아웃).
var bootstrapHTTP = &http.Client{Timeout: 5 * time.Second}

// clientIP 는 caller IP 를 X-Forwarded-For 첫 홉(없으면 RemoteAddr)에서 추출한다.
//
// ⚠️ 보안 주의(security-unverified): 표준 XFF 는 `client, proxy1, …` 순으로 좌→우 append 되어
// **첫 홉은 원 호출자가 보낸 값 = 클라이언트 스푸핑 가능**하다. 따라서 이 네트워크 게이트는
// (i) Tyk 가 ingress 의 inbound XFF 를 strip/overwrite 하고 (ii) gateway 포트가 외부에서 직접
// 도달 불가일 때에만 안전하다. 배포에서 두 전제를 실측 검증해야 하며, 미충족 시 게이트는
// Tyk IP allowlist 로 이전한다.
func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		first, _, _ := strings.Cut(xff, ",") // 첫 홉(없으면 전체)
		return strings.TrimSpace(first)
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// parseTrustedCIDRs 는 WALLPAD_BOOTSTRAP_TRUSTED_CIDR(쉼표구분 CIDR 목록)을 파싱한다.
// 컨테이너 배포에서는 호출자 IP 가 Docker 브리지 사설망 IP 이고 비컨테이너 dev 는 loopback 이므로
// 단일 CIDR 로는 둘을 동시에 못 덮는다 → 목록을 허용한다(prod 는 키오스크 서브넷으로 좁힌다).
// 빈 목록(미설정)·모든 항목 오설정 시 error → 호출부가 fail-closed(500)로 처리한다.
func parseTrustedCIDRs(raw string) ([]*net.IPNet, error) {
	var out []*net.IPNet
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		_, n, err := net.ParseCIDR(part)
		if err != nil {
			return nil, fmt.Errorf("invalid CIDR %q: %w", part, err)
		}
		out = append(out, n)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no trusted CIDR configured")
	}
	return out, nil
}

func anyContains(cidrs []*net.IPNet, ip net.IP) bool {
	for _, c := range cidrs {
		if c.Contains(ip) {
			return true
		}
	}
	return false
}

// handleWallpadBootstrapToken 는 월패드 브라우저에 wallpad-s2s client 토큰을 키리스로 발급한다
// (GET /api/wallpad/bootstrap-token). secret 은 서버 env 에만 존재하며 응답엔 access_token·
// expires_in 만 노출한다.
func (s *GatewayServer) handleWallpadBootstrapToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "405 Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}

	// 네트워크 게이트 — 신뢰 CIDR 목록 중 하나라도 매칭되면 통과, 아니면 403(브라우저에 자격 없음 →
	// 토큰 탈취 차단). 빈/전부-오설정 목록은 fail-closed(500): 배포가 WALLPAD_BOOTSTRAP_TRUSTED_CIDR 을
	// 반드시 설정해야 하며(컨테이너=Docker 사설망·비컨테이너 dev=loopback), 미설정 시 토큰을 절대 발급하지 않는다.
	cidrs, err := parseTrustedCIDRs(GlobalConfig.WallpadBootstrapTrustedCIDR)
	if err != nil {
		log.Error("invalid WALLPAD_BOOTSTRAP_TRUSTED_CIDR", "value", GlobalConfig.WallpadBootstrapTrustedCIDR, "err", err)
		http.Error(w, "500 Internal Server Error", http.StatusInternalServerError)
		return
	}
	ip := net.ParseIP(clientIP(r))
	if ip == nil || !anyContains(cidrs, ip) {
		log.Warn("wallpad bootstrap denied: untrusted network", "ip", clientIP(r), "event", "wallpad.bootstrap_denied")
		http.Error(w, "403 Forbidden: untrusted network", http.StatusForbidden)
		return
	}

	// 서버측 client_credentials 대행(secret 은 서버 env 에만). authServerURL 은 s2sClient 에 보관된
	// 정본 base(이미 trailing slash 제거됨)를 재사용 — 별도 config 키 없이 기존 S2S 배선과 합의한다.
	reqBody, _ := json.Marshal(map[string]string{
		"grant_type":    "client_credentials",
		"client_id":     GlobalConfig.WallpadS2SClientID,
		"client_secret": GlobalConfig.WallpadS2SSecret,
	})
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost,
		s.s2sClient.authServerURL+"/auth/token", bytes.NewReader(reqBody))
	if err != nil {
		log.Error("wallpad bootstrap: build token request failed", "err", err)
		http.Error(w, "502 Bad Gateway", http.StatusBadGateway)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	injectTrace(r.Context(), req)

	resp, err := bootstrapHTTP.Do(req)
	if err != nil {
		log.Error("wallpad bootstrap: client_credentials exchange failed", "err", err)
		http.Error(w, "502 Bad Gateway", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		log.Error("wallpad bootstrap: auth-server rejected", "status", resp.StatusCode)
		http.Error(w, "502 Bad Gateway", http.StatusBadGateway)
		return
	}

	var tok struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tok); err != nil || tok.AccessToken == "" {
		log.Error("wallpad bootstrap: decode token failed", "err", err)
		http.Error(w, "502 Bad Gateway", http.StatusBadGateway)
		return
	}

	// access_token·expires_in 만 반환(secret·token_type·기타 미노출).
	log.Info("wallpad bootstrap: client token issued", "ip", clientIP(r), "event", "wallpad.bootstrap_issued")
	jsonResponse(w, http.StatusOK, map[string]any{"access_token": tok.AccessToken, "expires_in": tok.ExpiresIn})
}
