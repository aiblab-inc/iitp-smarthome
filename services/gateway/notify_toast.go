package main

import (
	"context"
	"encoding/json"
	"time"

	"github.com/redis/go-redis/v9"
)

// N6 — WS-active 신호(대시보드 응시) + 웹 알림 토스트 출구.
// 정본: svc-gateway §171~181 · redis-keys §2·§6 · integration-messengers §6.2.
const (
	wsActiveKeyPrefix    = "omnihub:state:home:ws_active:"
	wsActiveChangedChan  = "omnihub:event:home:ws_active_changed"
	wsActiveTTL          = 30 * time.Second
	wsActiveRefresh      = 15 * time.Second
	notifyNormalChannel  = "omnihub:event:notify:dispatch"
	notifyCriticalStream = "omnihub:stream:notify:dispatch"
)

// setWSActive SETs/DELs state:home:ws_active:{user} on refcount transition and
// publishes event:home:ws_active_changed (전환 시에만). liveness-tied라 TTL 보유.
func setWSActive(userID string, active bool) {
	if GlobalRedis == nil || GlobalRedis.client == nil {
		return // Redis 미연결(테스트·부팅 초기) — ws_active 미러는 best-effort
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	key := wsActiveKeyPrefix + userID
	if active {
		val, _ := json.Marshal(map[string]string{"since": time.Now().UTC().Format(time.RFC3339)})
		if err := GlobalRedis.client.Set(ctx, key, val, wsActiveTTL).Err(); err != nil {
			log.Warn("ws_active SET failed", "user", userID, "err", err)
		}
	} else {
		if err := GlobalRedis.client.Del(ctx, key).Err(); err != nil {
			log.Warn("ws_active DEL failed", "user", userID, "err", err)
		}
	}
	payload, _ := json.Marshal(map[string]any{"user_id": userID, "active": active})
	if err := GlobalRedis.client.Publish(ctx, wsActiveChangedChan, payload).Err(); err != nil {
		log.Warn("ws_active_changed publish failed", "user", userID, "err", err)
	}
	log.Info("ws_active transition", "user", userID, "active", active, "event", "service.ws_active_changed")
}

// startWSActiveRefresh extends ws_active TTL for connected users (연결 유지 중 갱신).
func startWSActiveRefresh(ctx context.Context) {
	go func() {
		t := time.NewTicker(wsActiveRefresh)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				for _, uid := range activeUserIDs() {
					c, cancel := context.WithTimeout(ctx, 2*time.Second)
					val, _ := json.Marshal(map[string]string{"since": time.Now().UTC().Format(time.RFC3339)})
					_ = GlobalRedis.client.Set(c, wsActiveKeyPrefix+uid, val, wsActiveTTL).Err()
					cancel()
				}
			}
		}
	}()
}

// webToastMsg is the WS output frame for a web notification (N6).
type webToastMsg struct {
	Type     string `json:"type"` // "notify"
	Message  string `json:"message"`
	Severity string `json:"severity"`
}

func pushToast(userID, message, severity string) {
	b, _ := json.Marshal(webToastMsg{Type: "notify", Message: message, Severity: severity})
	pushToUser(userID, b) // 대상 user 활성 연결에만(없으면 no-op = skip)
}

// startNotifyToastConsumers consumes notify dispatch and toasts active web sessions.
//   - normal:   SUBSCRIBE event:notify:dispatch (JSON, best-effort)
//   - critical: groupless XREAD $ tail on stream:notify:dispatch (live-only, replay 없음)
//
// 둘 다 대상 user의 활성 WS 있으면 토스트, 없으면 무시(메신저가 처리).
func startNotifyToastConsumers(ctx context.Context) {
	// normal pub/sub
	go func() {
		sub := GlobalRedis.client.Subscribe(ctx, notifyNormalChannel)
		defer sub.Close()
		ch := sub.Channel()
		for {
			select {
			case <-ctx.Done():
				return
			case msg, ok := <-ch:
				if !ok {
					return
				}
				var n struct {
					TargetUserID string `json:"target_user_id"`
					Message      string `json:"message"`
					Severity     string `json:"severity"`
				}
				if err := json.Unmarshal([]byte(msg.Payload), &n); err != nil {
					log.Warn("notify(normal) decode failed", "err", err)
					continue
				}
				pushToast(n.TargetUserID, n.Message, n.Severity)
			}
		}
	}()

	// critical Stream tail (groupless XREAD from $; consumer group은 메신저 소유)
	go func() {
		lastID := "$"
		for {
			if ctx.Err() != nil {
				return
			}
			res, err := GlobalRedis.client.XRead(ctx, &redis.XReadArgs{
				Streams: []string{notifyCriticalStream, lastID},
				Block:   5 * time.Second,
				Count:   32,
			}).Result()
			if err != nil {
				if err == redis.Nil || ctx.Err() != nil {
					continue // 타임아웃(엔트리 없음) — 재대기
				}
				time.Sleep(time.Second)
				continue
			}
			for _, st := range res {
				for _, m := range st.Messages {
					lastID = m.ID
					target, _ := m.Values["target_user_id"].(string)
					message, _ := m.Values["message"].(string)
					severity, _ := m.Values["severity"].(string)
					if severity == "" {
						severity = "critical"
					}
					pushToast(target, message, severity)
				}
			}
		}
	}()
}
