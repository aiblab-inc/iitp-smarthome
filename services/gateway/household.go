package main

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/redis/go-redis/v9"
)

// Household — 세대 설정(D19 address/timezone). Gateway 소유 durable 정본(gateway.db household)
// + 제어망 미러(state:home:household). 정본: svc-gateway §202 · redis-keys §2.
const (
	householdStateKey         = "omnihub:state:home:household"
	householdUpdatedChannel   = "omnihub:event:home:household_updated"
	householdRedisWriteTimeout = 2 * time.Second
)

// GetHouseholdSnapshot reads all household kv rows from gateway.db (X2 재미러 출처).
func GetHouseholdSnapshot(ctx context.Context, s *GatewayServer) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT k, v FROM household")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, nil
}

// handleHousehold updates 세대 설정 (PUT /api/household, resident).
// SQLite durable 기록 후 state:home:household HSET + household_updated PUBLISH를
// 단일 Redis 트랜잭션(TxPipeline = MULTI/EXEC)으로 원자 적용한다(G8). Redis 실패 시 DB 롤백.
func (s *GatewayServer) handleHousehold(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
		return
	}

	var body struct {
		Address  string `json:"address"`
		Timezone string `json:"timezone"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || (body.Address == "" && body.Timezone == "") {
		http.Error(w, "Bad Request: at least one of address, timezone is required", http.StatusBadRequest)
		return
	}

	fields := map[string]string{}
	if body.Address != "" {
		fields["address"] = body.Address
	}
	if body.Timezone != "" {
		fields["timezone"] = body.Timezone
	}

	ctx := r.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		http.Error(w, "Internal error", http.StatusInternalServerError)
		return
	}
	for k, v := range fields {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO household (k, v) VALUES (?, ?) ON CONFLICT(k) DO UPDATE SET v = excluded.v`, k, v); err != nil {
			tx.Rollback()
			http.Error(w, "household upsert failed: "+err.Error(), http.StatusInternalServerError)
			return
		}
	}

	// 원자 HSET+PUBLISH (G8) — commit 전에 적용해 실패 시 DB 롤백
	rctx, cancel := context.WithTimeout(ctx, householdRedisWriteTimeout)
	defer cancel()
	hfields := make(map[string]any, len(fields))
	for k, v := range fields {
		hfields[k] = v
	}
	payload, _ := json.Marshal(fields)
	_, perr := GlobalRedis.client.TxPipelined(rctx, func(pipe redis.Pipeliner) error {
		pipe.HSet(rctx, householdStateKey, hfields)
		pipe.Publish(rctx, householdUpdatedChannel, payload)
		return nil
	})
	if perr != nil {
		tx.Rollback()
		http.Error(w, "redis mirror failed, sqlite rolled back: "+perr.Error(), http.StatusInternalServerError)
		return
	}

	if err := tx.Commit(); err != nil {
		http.Error(w, "sqlite commit failed: "+err.Error(), http.StatusInternalServerError)
		return
	}

	jsonResponse(w, http.StatusOK, map[string]string{"status": "household updated"})
}
