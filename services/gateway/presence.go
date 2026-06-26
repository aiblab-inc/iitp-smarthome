package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"sync"
	"time"
)

// Presence — 추정 재실(지오펜스 물리) 서브시스템 (D23-2 G2).
// 정본: svc-gateway.md 재실 § · db-schema §2.4 · redis-keys §2.
//   - state:home:presence Hash {user_id→{present,last_seen}} — Gateway 단일 writer, TTL 없음.
//   - event:home:presence_updated — 재실/외출 전환 시에만 발행 {user_id, present}.
//   - 기기 presence 토큰: 256-bit 불투명, SHA-256 해시만 SQLite 저장(평문 미보존).

const (
	presenceStateKey       = "omnihub:state:home:presence"
	presenceUpdatedChannel = "omnihub:event:home:presence_updated"
	presenceBackstop       = 30 * time.Minute // exit 이벤트 유실 backstop — last_seen 만료
	presenceSweepInterval  = 1 * time.Minute
)

// presenceRecord is the JSON value stored per user in state:home:presence.
type presenceRecord struct {
	Present  bool   `json:"present"`
	LastSeen string `json:"last_seen"` // ISO 8601 UTC
}

func hashPresenceToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// handlePresenceDeviceRegister issues a long-lived opaque presence token (1회 포그라운드, 인증).
// POST /api/presence/device/register (omnihub:resident)
//
// 갭C 정본(svc-gateway §186-187·db-schema §2.4): 바디 {device_id, home_bssids[]}. 멱등 집합 조립 A —
// 기존 X-Presence-Token을 동봉하고 그 토큰이 호출자 본인 행으로 풀리면 home_bssids만 in-place 갱신
// (토큰 재발급 없음·새 행 없음). 토큰 미동봉·무효·타인 소유면 신규 토큰(새 행) 발급.
func (s *GatewayServer) handlePresenceDeviceRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	session, ok := s.authorize(w, r, "omnihub:resident")
	if !ok {
		return
	}
	// 월패드 서비스 세션(user_id="")은 presence 소유자가 될 수 없다 — 빈 user_id 행·heartbeat 방지
	// (타 핸들러와 동일 가드, main.go IsWallpad 패턴). 월패드는 이 엔드포인트 비호출자 — 방어.
	if session.IsWallpad || session.ID == "" {
		http.Error(w, "Forbidden: presence registration requires a user session", http.StatusForbidden)
		return
	}
	var body struct {
		DeviceID   string   `json:"device_id"`
		HomeBssids []string `json:"home_bssids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.DeviceID == "" {
		http.Error(w, "Bad Request: device_id is required", http.StatusBadRequest)
		return
	}
	// nil → 빈 집합(NOT NULL DEFAULT '[]' 정합). 자가보고 집합은 검증하지 않는다(저위험).
	if body.HomeBssids == nil {
		body.HomeBssids = []string{}
	}
	bssidsJSON, _ := json.Marshal(body.HomeBssids)

	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()

	// 집합 조립 A: 본인 토큰 동봉 재등록이면 home_bssids만 in-place 갱신(토큰 재발급 없음).
	if existing := r.Header.Get("X-Presence-Token"); existing != "" {
		var owner string
		err := s.db.QueryRowContext(ctx, `SELECT user_id FROM presence_devices WHERE token_hash = ?`,
			hashPresenceToken(existing)).Scan(&owner)
		if err == nil && owner == session.ID {
			if _, err := s.db.ExecContext(ctx,
				`UPDATE presence_devices SET home_bssids = ? WHERE token_hash = ?`,
				string(bssidsJSON), hashPresenceToken(existing)); err != nil {
				log.Error("presence_devices upsert failed", "user", session.ID, "err", err)
				http.Error(w, "Failed to register presence device", http.StatusInternalServerError)
				return
			}
			jsonResponse(w, http.StatusOK, map[string]string{"presence_token": existing})
			return
		}
		// 무효·타인 소유 → 신규 발급으로 폴백(정본: 미동봉/분실 → 신규).
	}

	// 256-bit 불투명 토큰 생성 → SHA-256 해시만 저장(평문 미보존), 토큰은 1회 반환
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		log.Error("presence token rand failed", "err", err)
		http.Error(w, "Internal error", http.StatusInternalServerError)
		return
	}
	token := hex.EncodeToString(raw)

	_, err := s.db.ExecContext(ctx,
		`INSERT OR REPLACE INTO presence_devices (token_hash, user_id, device_id, home_bssids, created_at) VALUES (?, ?, ?, ?, ?)`,
		hashPresenceToken(token), session.ID, body.DeviceID, string(bssidsJSON), time.Now().UTC().Format(time.RFC3339))
	if err != nil {
		log.Error("presence_devices insert failed", "user", session.ID, "err", err)
		http.Error(w, "Failed to register presence device", http.StatusInternalServerError)
		return
	}

	jsonResponse(w, http.StatusOK, map[string]string{"presence_token": token})
}

// handlePresenceHeartbeat reports geofence enter/exit. Tyk keyless + X-Presence-Token (사용자 JWT 불요).
// POST /api/presence/heartbeat  body {present: bool}
func (s *GatewayServer) handlePresenceHeartbeat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	token := r.Header.Get("X-Presence-Token")
	if token == "" {
		http.Error(w, "Unauthorized: X-Presence-Token required", http.StatusUnauthorized)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()

	var userID string
	err := s.db.QueryRowContext(ctx, `SELECT user_id FROM presence_devices WHERE token_hash = ?`,
		hashPresenceToken(token)).Scan(&userID)
	if err != nil {
		http.Error(w, "Forbidden: invalid presence token", http.StatusForbidden)
		return
	}

	var body struct {
		Present bool `json:"present"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "Bad Request: present (bool) required", http.StatusBadRequest)
		return
	}

	s.writePresence(ctx, userID, body.Present)
	jsonResponse(w, http.StatusOK, map[string]bool{"ok": true})
}

// writePresence is the single-writer update of state:home:presence + transition-only event.
func (s *GatewayServer) writePresence(ctx context.Context, userID string, present bool) {
	// per-user 직렬화 — "단일 writer"는 단일 프로세스지 단일 goroutine 이 아니다. 동일 유저 동시 heartbeat 가
	// HGet→changed→HSet→Publish 를 인터리브하면 중복 presence_updated 가 나간다. userID 별 뮤텍스로 차단.
	muAny, _ := s.presenceMu.LoadOrStore(userID, &sync.Mutex{})
	mu := muAny.(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()

	// 전환 판정을 위해 직전 값을 읽는다.
	changed := true
	if prior, err := GlobalRedis.client.HGet(ctx, presenceStateKey, userID).Result(); err == nil && prior != "" {
		var pr presenceRecord
		if json.Unmarshal([]byte(prior), &pr) == nil {
			changed = pr.Present != present
		}
	}

	val, _ := json.Marshal(presenceRecord{Present: present, LastSeen: time.Now().UTC().Format(time.RFC3339)})
	if err := GlobalRedis.client.HSet(ctx, presenceStateKey, userID, val).Err(); err != nil {
		log.Error("presence HSET failed", "user", userID, "err", err)
		return
	}

	if changed {
		payload, _ := json.Marshal(map[string]any{"user_id": userID, "present": present})
		if err := GlobalRedis.client.Publish(ctx, presenceUpdatedChannel, payload).Err(); err != nil {
			log.Warn("presence_updated publish failed", "user", userID, "err", err)
		}
		log.Info("presence transition", "user", userID, "present", present, "event", "presence.changed")
	}
}

// startPresenceBackstop flips stale present-true entries to absent (exit 이벤트 유실 backstop).
// last_seen이 presenceBackstop을 초과한 present=true 엔트리를 외출 전환시킨다.
func (s *GatewayServer) startPresenceBackstop(ctx context.Context) {
	go func() {
		t := time.NewTicker(presenceSweepInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				s.sweepPresence(ctx)
			}
		}
	}()
}

func (s *GatewayServer) sweepPresence(ctx context.Context) {
	c, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	all, err := GlobalRedis.client.HGetAll(c, presenceStateKey).Result()
	if err != nil {
		return
	}
	now := time.Now().UTC()
	for userID, raw := range all {
		var pr presenceRecord
		if json.Unmarshal([]byte(raw), &pr) != nil || !pr.Present {
			continue
		}
		ls, err := time.Parse(time.RFC3339, pr.LastSeen)
		if err != nil || now.Sub(ls) < presenceBackstop {
			continue
		}
		// stale present=true → 외출 전환(backstop)
		s.writePresence(c, userID, false)
		log.Info("presence backstop expired → absent", "user", userID, "last_seen", pr.LastSeen, "event", "presence.expired")
	}
}
