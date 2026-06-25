package main

import (
	"context"
	"time"
)

// reMirrorAll re-populates Gateway-owned Redis keys from gateway.db (X2, redis-keys §11.6).
// 콜드스타트 + Redis 재시작(reconnect) 양쪽에서 호출된다. 비-TTL state는 LRU 축출 불가이므로
// 전체 유실=재시작=항상 disconnect → reconnect 핸들러가 유일한 트리거.
//   - gateway.db 소유분(spaces·household·reg) = 무조건 재미러(HSET → PUBLISH 순서 규칙).
//   - aib-auth 미러(profiles·messenger_routing) = best-effort, 전체 재미러를 블로킹하지 않음.
func (s *GatewayServer) reMirrorAll() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// 센티넬: spaces 존재 = 이미 populated(pool 성장 등 정상 재연결엔 no-op).
	// spaces는 migration v3로 항상 시드되므로 부재 = Redis 전체 유실(재시작/콜드스타트).
	if n, err := GlobalRedis.client.Exists(ctx, RedisKeySpaces).Result(); err == nil && n > 0 {
		return
	}
	log.Info("Redis re-mirror (X2): empty control cache detected, re-populating Gateway-owned keys", "event", "service.remirror_started")

	snapshot, err := GetHomeProfileSnapshot(ctx, s.db)
	if err != nil {
		log.Error("re-mirror snapshot query failed", "err", err)
		return
	}

	// gateway.db 소유분 무조건 재미러 (HSET 먼저)
	for _, sp := range snapshot.Spaces {
		if err := GlobalRedis.HSetSpace(ctx, sp.Id, sp.Name); err != nil {
			log.Warn("re-mirror HSetSpace failed", "space_id", sp.Id, "err", err)
		}
	}
	for _, r := range snapshot.DeviceRegistrations {
		if err := GlobalRedis.HSetDeviceReg(ctx, r.NodeId, r.EndpointId, r.Label, r.SpaceId, r.DeviceType); err != nil {
			log.Warn("re-mirror HSetDeviceReg failed", "node_id", r.NodeId, "err", err)
		}
	}
	if hh, err := GetHouseholdSnapshot(ctx, s); err == nil && len(hh) > 0 {
		fields := make(map[string]any, len(hh))
		for k, v := range hh {
			fields[k] = v
		}
		if err := GlobalRedis.client.HSet(ctx, householdStateKey, fields).Err(); err != nil {
			log.Warn("re-mirror household HSET failed", "err", err)
		}
	}

	// PUBLISH 이후 (소비자 self-heal 유도 — §11.6 순서 규칙: HSET→PUBLISH 필수)
	if err := GlobalRedis.PublishProfileUpdated(ctx, snapshot); err != nil {
		log.Warn("re-mirror profile_updated publish failed", "err", err)
	}
	_ = GlobalRedis.client.Publish(ctx, householdUpdatedChannel, "{}").Err()

	// aib-auth 미러(profiles·messenger_routing) = best-effort, 비블로킹(복구 중 aib-auth도 down 가능)
	if s.s2sClient != nil {
		go func() {
			bctx, bcancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer bcancel()
			if err := s.s2sClient.BootstrapProfiles(bctx); err != nil {
				log.Warn("re-mirror profiles best-effort failed (aib-auth down?)", "err", err)
			}
		}()
	}

	log.Info("Redis re-mirror complete", "spaces", len(snapshot.Spaces), "regs", len(snapshot.DeviceRegistrations), "event", "service.remirror_complete")
}

// startReMirror registers the reconnect callback and runs the cold-start mirror once.
func (s *GatewayServer) startReMirror() {
	SetReconnectCallback(s.reMirrorAll)
	// 콜드스타트: 최초 OnConnect는 콜백 등록 전(InitRedis 시점)이라 발화 못함 → 1회 명시 호출.
	go func() {
		time.Sleep(500 * time.Millisecond)
		s.reMirrorAll()
	}()
}
