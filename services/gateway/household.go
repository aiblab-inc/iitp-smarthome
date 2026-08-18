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
	householdStateKey          = "omnihub:state:home:household"
	householdUpdatedChannel    = "omnihub:event:home:household_updated"
	householdRedisWriteTimeout = 2 * time.Second
	// timezone·locale 기본값 — 기능적 필수(quiet-hours messenger §6.2·scheduler·i18n)라
	// 미제공 시 보장한다(set-if-missing, 기존 사용자 값은 미덮어쓰기). household 레코드 존재 ⇒
	// tz·locale set 불변식 → setup 완료조건이 address만 봐도 충분(D19 §4·#7).
	householdDefaultTimezone = "Asia/Seoul"
	householdDefaultLocale   = "ko"

	// PUT /api/household 응답의 `geocode` 값 — 주소→lat/lon 파생 결과를 클라에 알린다
	// (저장 자체는 어느 값이든 성공: 비차단 안내용). 주소 미제출 시 필드 자체가 부재.
	geocodeOK           = "ok"             // 파생 성공 — lat/lon 갱신됨
	geocodeSkippedNoKey = "skipped_no_key" // KAKAO_REST_API_KEY 미설정 — 시도 안 함
	geocodeFailed       = "failed"         // 호출/미매칭 실패 — 이전 lat/lon 유지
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

// handleHousehold dispatches 세대 설정 조회(GET)·수정(PUT) — 둘 다 resident.
func (s *GatewayServer) handleHousehold(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleHouseholdGet(w, r)
	case http.MethodPut:
		s.handleHouseholdPut(w, r)
	default:
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
	}
}

// handleHouseholdGet returns the household 설정 snapshot for 폼 prefill
// (GET /api/household, resident — GAP A). 확장 필드 전체(household_name·address·
// timezone·locale) + 파생 lat/lon 반환. 미설정 키는 결과에서 부재(빈 세대=`{}`).
func (s *GatewayServer) handleHouseholdGet(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
		return
	}
	hh, err := GetHouseholdSnapshot(r.Context(), s)
	if err != nil {
		log.Error("household snapshot read failed", "err", err)
		http.Error(w, "Failed to read household", http.StatusInternalServerError)
		return
	}
	if hh == nil {
		hh = map[string]string{}
	}
	jsonResponse(w, http.StatusOK, hh)
}

// handleHouseholdPut updates 세대 설정 (PUT /api/household, resident).
// SQLite durable 기록 후 state:home:household HSET + household_updated PUBLISH를
// 단일 Redis 트랜잭션(TxPipeline = MULTI/EXEC)으로 원자 적용한다(G8). Redis 실패 시 DB 롤백.
// 주소 제공 시 lat/lon 을 Kakao 주소검색으로 서버 파생한다(GAP A 선택지 A, best-effort).
// 파생 결과는 응답 `geocode`(ok|skipped_no_key|failed)로 알린다 — 저장 성공과 독립(비차단).
func (s *GatewayServer) handleHouseholdPut(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
		return
	}

	var body struct {
		HouseholdName string `json:"household_name"`
		Address       string `json:"address"`
		Timezone      string `json:"timezone"`
		Locale        string `json:"locale"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil ||
		(body.HouseholdName == "" && body.Address == "" && body.Timezone == "" && body.Locale == "") {
		http.Error(w, "Bad Request: at least one of household_name, address, timezone, locale is required", http.StatusBadRequest)
		return
	}

	// 제공값 = 덮어쓰기(upsert).
	fields := map[string]string{}
	if body.HouseholdName != "" {
		fields["household_name"] = body.HouseholdName
	}
	if body.Address != "" {
		fields["address"] = body.Address
	}
	if body.Timezone != "" {
		fields["timezone"] = body.Timezone
	}
	if body.Locale != "" {
		fields["locale"] = body.Locale
	}
	// tz·locale 기본값 = set-if-missing(기존 값 미덮어쓰기). 제공값에 있으면 아래 DO NOTHING/HSetNX는 no-op.
	defaults := map[string]string{"timezone": householdDefaultTimezone, "locale": householdDefaultLocale}

	ctx := r.Context()

	// 주소 제공 시 lat/lon 서버 파생 (GAP A 선택지 A — Kakao 주소검색, best-effort).
	// 클라는 lat/lon 을 보내지 않는다(서버 파생 read-only). 키 부재·미매칭·네트워크
	// 실패는 graceful degrade(주소·tz·locale 저장엔 영향 없음). 주소 변경 시 갱신.
	//
	// ⚠️ degrade 는 **조용해선 안 된다**: 파생 실패를 알리지 않으면 세대가 lat/lon 없이
	// "설정 완료"로 판정되고(`setup/status` 는 address 존재만 본다) 날씨·"근처" 검색이
	// 한참 뒤 원인불명으로 깨진다. 결과를 응답 `geocode` 로 실어 클라가 비차단 안내를
	// 띄우게 하고, 운영 질의를 위해 `event` 태그를 남긴다(키 부재 케이스 포함).
	geocodeResult := ""
	if body.Address != "" {
		if GlobalConfig == nil || GlobalConfig.KakaoRESTKey == "" {
			geocodeResult = geocodeSkippedNoKey
			log.Warn("household lat/lon 파생 생략 — KAKAO_REST_API_KEY 미설정",
				"event", "household.geocode_failed", "reason", "no_key")
		} else if lat, lon, ok := geocodeAddress(ctx, GlobalConfig.KakaoRESTKey, body.Address); ok {
			fields["lat"] = lat
			fields["lon"] = lon
			geocodeResult = geocodeOK
		} else {
			geocodeResult = geocodeFailed
			log.Warn("household geocode 실패 — lat/lon 파생 생략(degrade)",
				"event", "household.geocode_failed", "reason", "lookup_failed", "address_len", len(body.Address))
		}
	}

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
	for k, v := range defaults {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO household (k, v) VALUES (?, ?) ON CONFLICT(k) DO NOTHING`, k, v); err != nil {
			tx.Rollback()
			http.Error(w, "household default upsert failed: "+err.Error(), http.StatusInternalServerError)
			return
		}
	}

	// 원자 HSET+PUBLISH (G8) — commit 전에 적용해 실패 시 DB 롤백.
	// 제공값은 HSet(덮어쓰기), 기본값은 HSetNX(부재 시에만) — SQLite DO UPDATE/DO NOTHING와 동형.
	rctx, cancel := context.WithTimeout(ctx, householdRedisWriteTimeout)
	defer cancel()
	hfields := make(map[string]any, len(fields))
	for k, v := range fields {
		hfields[k] = v
	}
	payload, _ := json.Marshal(fields)
	_, perr := GlobalRedis.client.TxPipelined(rctx, func(pipe redis.Pipeliner) error {
		pipe.HSet(rctx, householdStateKey, hfields)
		for k, v := range defaults {
			pipe.HSetNX(rctx, householdStateKey, k, v)
		}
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

	// `geocode` 는 주소를 제출한 요청에만 실린다(주소 미제출 = 파생 시도 자체가 없음).
	resp := map[string]string{"status": "household updated"}
	if geocodeResult != "" {
		resp["geocode"] = geocodeResult
	}
	jsonResponse(w, http.StatusOK, resp)
}
