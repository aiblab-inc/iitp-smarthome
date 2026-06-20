package main

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
	"google.golang.org/protobuf/types/known/structpb"
)

// healthTTL — sys:health:{name} 만료(코어와 동형 EX 15s, 5s 간격 갱신 — ipc-contracts §8.3).
const healthTTL = 15 * time.Second

// Writer — relay 의 Redis 쓰기(키 prefix 권위 = 인증 service_name, redis-keys §9). 확장은 Redis 무접근.
type Writer struct {
	rdb *redis.Client
}

func NewWriter(rdb *redis.Client) *Writer { return &Writer{rdb: rdb} }

func stateKey(name, slot string) string {
	return fmt.Sprintf("omnihub:state:ext:%s:%s", name, slot)
}

// encodeStateFields 는 state Struct 의 top-level 필드를 JSON_PER_FIELD(필드별 JSON 인코딩)로 변환한다
// (redis-keys §9 — state:home:profiles 와 동형 코덱). nil/빈 Struct → 빈 맵(호출부가 DEL-only 처리).
func encodeStateFields(state *structpb.Struct) (map[string]any, error) {
	fields := map[string]any{}
	if state == nil {
		return fields, nil
	}
	for k, v := range state.AsMap() {
		b, err := json.Marshal(v)
		if err != nil {
			return nil, fmt.Errorf("marshal field %q: %w", k, err)
		}
		fields[k] = b
	}
	return fields, nil
}

// PublishState 는 state:ext:{name}:{slot} 를 Hash(JSON_PER_FIELD)로 전체 교체한다 — MULTI{DEL; HSET}
// (whole-snapshot REPLACE, redis-keys §9). top-level 필드별 JSON 인코딩(state:home:profiles 와 동형).
func (w *Writer) PublishState(ctx context.Context, name, slot string, state *structpb.Struct) error {
	key := stateKey(name, slot)
	fields, err := encodeStateFields(state)
	if err != nil {
		return err
	}
	_, err = w.rdb.TxPipelined(ctx, func(p redis.Pipeliner) error {
		p.Del(ctx, key)
		if len(fields) > 0 {
			p.HSet(ctx, key, fields) // 빈 스냅샷이면 HSET 생략(빈 HSET = Redis 에러) → DEL-only(슬롯 클리어)
		}
		return nil
	})
	return err
}

// EmitEvent 는 event:ext:{name}:{type} 채널에 페이로드(JSON)를 PUBLISH 한다(휘발, redis-keys §9).
func (w *Writer) EmitEvent(ctx context.Context, name, eventType string, payload *structpb.Struct) error {
	channel := fmt.Sprintf("omnihub:event:ext:%s:%s", name, eventType)
	var body []byte
	if payload != nil {
		b, err := json.Marshal(payload.AsMap())
		if err != nil {
			return fmt.Errorf("marshal payload: %w", err)
		}
		body = b
	} else {
		body = []byte("{}")
	}
	return w.rdb.Publish(ctx, channel, body).Err()
}

// Heartbeat 는 sys:health:{name} 를 SET(EX 15s)해 확장 liveness 를 대행한다(확장 self-SET 불가, §8.3).
func (w *Writer) Heartbeat(ctx context.Context, name string) error {
	key := fmt.Sprintf("omnihub:sys:health:%s", name)
	return w.rdb.Set(ctx, key, time.Now().UTC().Format(time.RFC3339), healthTTL).Err()
}
