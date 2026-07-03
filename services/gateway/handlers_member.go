package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/shared-go/auth_s2s"
)

// handleWallpadMembers serves the household member roster for the wallpad name picker
// (GET /api/wallpad/members, D26 #5 · auth.md §2.9). resident-gated: 주 소비자는 월패드
// baseline 세션(omnihub:resident 신원-매핑)이며, 사용자가 PIN-chat 승급 전 이름을 고르는
// 용도다. {id,name}만 투영(PII 차단). 단일 세대라 무필터 = 전체 거주자(take≤50).
func (s *GatewayServer) handleWallpadMembers(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "405 Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
		return
	}
	members, err := s.s2sClient.ListMembers(r.Context())
	if err != nil {
		log.Error("Failed to list household members", "err", err)
		http.Error(w, "500 Internal Server Error: member roster unavailable", http.StatusInternalServerError)
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{"members": members})
}

// handleWallpadChatAuth performs the wallpad PIN delegation → WS OTT exchange (auth.md §2.9
// Option A, D26 #4). POST /api/wallpad/chat-auth {user_id, pin}. 월패드 기기 전용(SERVICE 신원).
// Gateway가 gateway-s2s 자격으로 ③ PIN 검증·사용자 토큰 발급 → ④ 그 토큰으로 OTT 발급을 중개하고,
// 월패드엔 OTT만 반환한다(사용자 토큰 미반환·미캐시). 월패드는 그 OTT로 WS를 ⑤ 재인증해 chat 승급.
func (s *GatewayServer) handleWallpadChatAuth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "405 Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	session, err := s.authenticate(r)
	if err != nil {
		http.Error(w, "401 Unauthorized", http.StatusUnauthorized)
		return
	}
	if !session.IsWallpad { // chat-auth는 월패드 기기 전용 (PIN 위임 중개) — 일반 사용자 거부
		log.Warn("chat-auth denied: not a wallpad device session", "user", session.ID)
		http.Error(w, "403 Forbidden: wallpad device only", http.StatusForbidden)
		return
	}

	var body struct {
		UserID string `json:"user_id"`
		PIN    string `json:"pin"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.UserID == "" || body.PIN == "" {
		http.Error(w, "400 Bad Request: user_id and pin are required", http.StatusBadRequest)
		return
	}

	// ③④ PIN 위임 → OTT (PIN 토큰은 래퍼 내부에서 폐기, OTT만 escape).
	ott, err := s.s2sClient.IssueChatAuthOTT(r.Context(), body.UserID, body.PIN)
	if err != nil {
		// PIN 도메인 에러(invalid_pin·pin_locked·pin_not_set 등)는 코드·상태 그대로 전파(재시도 금지 — lockout 보호).
		if se, ok := auth_s2s.AsS2sError(err); ok {
			log.Warn("wallpad chat-auth PIN delegation rejected", "user", body.UserID, "code", se.Code, "status", se.StatusCode)
			jsonResponse(w, se.StatusCode, map[string]any{"error": se.Code, "message": se.Message})
			return
		}
		log.Error("wallpad chat-auth exchange failed", "user", body.UserID, "err", err)
		http.Error(w, "502 Bad Gateway: chat-auth exchange failed", http.StatusBadGateway)
		return
	}

	jsonResponse(w, http.StatusOK, map[string]any{"token": ott, "scope": wsOTTScope})
}

// handleMemberProfiles serves the household member-profile routes (D26 #6 · svc-gateway.md 프로필):
//
//	GET     /api/member-profiles            admin:*           전 세대원 프로필 목록(caregiver B)
//	GET·PUT /api/member-profiles/{user_id}  admin:* OR self   단일 세대원 프로필 조회·편집
//	GET·PUT /api/member-profiles/me         self (=self id)   본인 프로필 self-service
//
// 정본=aib-auth. Gateway는 scope 게이트(admin:*/self) 통과 후에만 자체 S2S로
// /internal/users/{id}/profile GET/PUT(B3)을 호출하고 state:home:profiles에 write-through 미러한다
// (/admin/* 아님 — service 토큰 거부, auth.md §2.9 B3). 월패드 기기 세션은 admin:*·self 어느 쪽도
// 아니라 구조적 제외(§9-A 마스킹).
func (s *GatewayServer) handleMemberProfiles(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/member-profiles"), "/")

	// 목록: GET /api/member-profiles — admin:* 전용.
	if rest == "" {
		if r.Method != http.MethodGet {
			http.Error(w, "405 Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		if _, ok := s.authorize(w, r, "admin:*"); !ok {
			return
		}
		profiles, err := s.s2sClient.ListMemberProfiles(r.Context())
		if err != nil {
			log.Error("Failed to list member profiles", "err", err)
			http.Error(w, "500 Internal Server Error: member profiles unavailable", http.StatusInternalServerError)
			return
		}
		jsonResponse(w, http.StatusOK, map[string]any{"profiles": profiles})
		return
	}

	// 단일: GET·PUT /api/member-profiles/{user_id|me} — admin:* OR self.
	session, err := s.authenticate(r)
	if err != nil {
		http.Error(w, "401 Unauthorized", http.StatusUnauthorized)
		return
	}
	targetID := rest
	if targetID == "me" {
		targetID = session.ID // 월패드 기기 세션은 ID="" → self 불성립 → 아래 게이트에서 403
	}
	// 경로 끝 세그먼트만 user_id로 받는다 — 추가 `/`(예: /{id}/extra·traversal)는 S2S URL을 오염시키므로 거부.
	if strings.Contains(targetID, "/") {
		http.Error(w, "400 Bad Request: invalid user_id", http.StatusBadRequest)
		return
	}
	isAdmin := containsString(session.Scopes, "admin:*")
	isSelf := session.ID != "" && session.ID == targetID
	if !isAdmin && !isSelf {
		log.Warn("member-profile access denied", "caller", session.ID, "target", targetID)
		http.Error(w, "403 Forbidden: admin:* or self required", http.StatusForbidden)
		return
	}
	if targetID == "" {
		http.Error(w, "400 Bad Request: user_id required", http.StatusBadRequest)
		return
	}

	switch r.Method {
	case http.MethodGet:
		raw, err := s.s2sClient.GetUserProfile(r.Context(), targetID)
		if err != nil {
			s.writeProfileError(w, "fetch", targetID, err)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(raw)
	case http.MethodPut:
		var body struct {
			ProfileData map[string]any `json:"profile_data"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.ProfileData == nil {
			http.Error(w, "400 Bad Request: profile_data is required", http.StatusBadRequest)
			return
		}
		// B3 coarse merge(키 제공=덮어쓰기, nil 값=삭제, 미지정=유지) + state:home:profiles write-through(#1).
		raw, err := s.s2sClient.UpdateUserProfile(r.Context(), targetID, body.ProfileData)
		if err != nil {
			s.writeProfileError(w, "update", targetID, err)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(raw)
		// L2 — 프로필 변경(특히 accounts.{telegram,discord}·quiet_hours)을 전 서비스에 통지:
		// messenger 역색인 재구성·agent self-heal 트리거. write-through 가 messenger_routing 을
		// 이미 미러링했으므로 소비자는 이 발행을 받고 즉시 재조회한다. best-effort(실패해도 PUT 응답 무영향).
		// db 미초기화(테스트·degraded) 시 스냅샷 조회를 건너뛴다 — 발행은 db+redis 동반 기동 전제.
		if s.db != nil {
			if err := TriggerProfileUpdateEvent(r.Context(), s.db); err != nil {
				log.Warn("profile_updated publish after member-profile update failed", "target", targetID, "err", err)
			}
		}
	case http.MethodDelete:
		// (a) M7 계정 삭제 후 미러 정리 — admin:* 전용. admin.deleteUser(SDK 직접)는 Gateway 미관측이라
		// 웹이 이 멱등 purge로 state:home:profiles·messenger_routing·presence + presence_devices 고아를
		// 정리한다(DESIGN D19 §5·§7). aib-auth 계정 삭제 자체가 아님(미러 정리 backstop) → self(비-admin)
		// 거부: 계정 삭제 정리는 caregiver(admin:*) 권한이다.
		if !isAdmin {
			http.Error(w, "403 Forbidden: admin:* required", http.StatusForbidden)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		s.purgeMemberMirror(ctx, targetID)
		// L2 정합 — messenger_routing HDEL은 역색인 재구성을 자동 트리거하지 않는다(소비자 routing.py는
		// profile_updated 에만 HGETALL REPLACE). PUT 경로와 동형으로 발행해 삭제된 user의
		// (provider,external_id)→user 역색인 엔트리를 드롭(고스트 라우팅 차단). best-effort·db nil 가드.
		if s.db != nil {
			if err := TriggerProfileUpdateEvent(ctx, s.db); err != nil {
				log.Warn("profile_updated publish after member delete failed", "target", targetID, "err", err)
			}
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "405 Method Not Allowed", http.StatusMethodNotAllowed)
	}
}

// purgeMemberMirror removes every per-user mirror Gateway holds for a deleted household member
// (a, DESIGN D19 §5·§7): state:home:profiles · messenger_routing · presence Hash 필드 +
// presence_devices 행. 멱등 — 대상 부재 시 HDEL=0·DELETE=0 rows, 에러 아님. nil Redis/db는
// degraded skip(방어적). aib-auth 정본 삭제(anonymize)는 web Browser SDK 직접이고, 이건 그 뒤
// Gateway 캐시 정합을 맞추는 promptness purge(정합 backstop=재미러 status 게이트 (b)).
func (s *GatewayServer) purgeMemberMirror(ctx context.Context, userID string) {
	if GlobalRedis != nil && GlobalRedis.client != nil {
		for _, key := range []string{
			"omnihub:state:home:profiles",
			"omnihub:state:home:messenger_routing",
			presenceStateKey,
		} {
			if err := GlobalRedis.client.HDel(ctx, key, userID).Err(); err != nil {
				log.Warn("purge member mirror HDEL failed", "key", key, "user", userID, "err", err)
			}
		}
	}
	if s.db != nil {
		if _, err := s.db.ExecContext(ctx, `DELETE FROM presence_devices WHERE user_id = ?`, userID); err != nil {
			log.Warn("purge presence_devices failed", "user", userID, "err", err)
		}
	}
	log.Info("purged member mirror after account delete", "user", userID, "event", "member.purged")
}

// writeProfileError maps an aib-auth S2S upstream error to a faithful HTTP response (e.g.
// user_not_found → 404), else a 502. Domain codes are preserved so the caller can branch.
func (s *GatewayServer) writeProfileError(w http.ResponseWriter, op, target string, err error) {
	if se, ok := auth_s2s.AsS2sError(err); ok {
		log.Warn("member-profile "+op+" upstream error", "target", target, "code", se.Code, "status", se.StatusCode)
		jsonResponse(w, se.StatusCode, map[string]any{"error": se.Code, "message": se.Message})
		return
	}
	log.Error("member-profile "+op+" failed", "target", target, "err", err)
	http.Error(w, "502 Bad Gateway: profile "+op+" failed", http.StatusBadGateway)
}

// commissionEvent maps a commissioning result to the canonical event tag (logging.md taxonomy):
// success → device.commissioned, failure → device.commission_failed (event ⊥ level).
func commissionEvent(success bool) string {
	if success {
		return "device.commissioned"
	}
	return "device.commission_failed"
}
