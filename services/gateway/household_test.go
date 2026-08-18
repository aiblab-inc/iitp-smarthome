package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func newHouseholdServer(t *testing.T) (*GatewayServer, func()) {
	t.Helper()
	tempDir, err := os.MkdirTemp("", "omnihub_household_test_*")
	if err != nil {
		t.Fatalf("tempdir: %v", err)
	}
	GlobalConfig = &Config{DBPath: filepath.Join(tempDir, "gw.db")}
	db, err := InitDatabase()
	if err != nil {
		t.Fatalf("db: %v", err)
	}
	mr, err := miniredis.Run()
	if err != nil {
		t.Fatalf("miniredis: %v", err)
	}
	GlobalRedis = &RedisService{client: redis.NewClient(&redis.Options{Addr: mr.Addr()})}
	return &GatewayServer{db: db}, func() { db.Close(); mr.Close(); os.RemoveAll(tempDir) }
}

func householdPUT(bodyJSON string) *http.Request {
	req := httptest.NewRequest(http.MethodPut, "/api/household", strings.NewReader(bodyJSON))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-User-Id", "u-1")
	req.Header.Set("X-User-Scopes", tykScopes("omnihub:resident"))
	return req
}

func householdGET() *http.Request {
	req := httptest.NewRequest(http.MethodGet, "/api/household", nil)
	req.Header.Set("X-User-Id", "u-1")
	req.Header.Set("X-User-Scopes", tykScopes("omnihub:resident"))
	return req
}

// stubKakao installs an httptest server returning a canned Kakao 주소검색 응답 and
// points geocodeAddress at it (+ sets GlobalConfig.KakaoRESTKey). Returns a restore fn.
// Asserts the KakaoAK Authorization header is present (계약 회귀 가드).
func stubKakao(t *testing.T, respJSON string) func() {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); !strings.HasPrefix(got, "KakaoAK ") {
			t.Errorf("missing KakaoAK auth header: %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(respJSON))
	}))
	prevURL := kakaoAddressURL
	kakaoAddressURL = srv.URL
	if GlobalConfig != nil {
		GlobalConfig.KakaoRESTKey = "test-key"
	}
	return func() {
		kakaoAddressURL = prevURL
		srv.Close()
		if GlobalConfig != nil {
			GlobalConfig.KakaoRESTKey = ""
		}
	}
}

// 판교글로벌비즈센터(창업로 43) 실측 좌표 — 라이브 검증값(2026-06-22).
const kakaoPangyoResp = `{"documents":[{"x":"127.096466506986","y":"37.4117815481738","address_name":"경기 성남시 수정구 창업로 43"}],"meta":{"total_count":1}}`

// TestGeocodeAddress_Success verifies x→lon, y→lat 매핑(뒤집힘 회귀 가드).
func TestGeocodeAddress_Success(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(kakaoPangyoResp))
	}))
	defer srv.Close()
	prev := kakaoAddressURL
	kakaoAddressURL = srv.URL
	defer func() { kakaoAddressURL = prev }()

	lat, lon, ok := geocodeAddress(context.Background(), "k", "경기도 성남시 수정구 창업로 43")
	if !ok {
		t.Fatal("expected ok")
	}
	if lat != "37.4117815481738" {
		t.Errorf("lat(=y) wrong: %q", lat)
	}
	if lon != "127.096466506986" {
		t.Errorf("lon(=x) wrong: %q", lon)
	}
}

// TestGeocodeAddress_Degrade verifies 키부재·미매칭이 ok=false (graceful degrade).
func TestGeocodeAddress_Degrade(t *testing.T) {
	if _, _, ok := geocodeAddress(context.Background(), "", "주소"); ok {
		t.Error("empty key must degrade")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"documents":[],"meta":{"total_count":0}}`))
	}))
	defer srv.Close()
	prev := kakaoAddressURL
	kakaoAddressURL = srv.URL
	defer func() { kakaoAddressURL = prev }()
	if _, _, ok := geocodeAddress(context.Background(), "k", "없는주소"); ok {
		t.Error("empty documents must degrade")
	}
}

// TestHousehold_DefaultsTimezoneLocale verifies an address-only PUT fills timezone/locale
// with their defaults (set-if-missing) in both SQLite and the Redis mirror.
func TestHousehold_DefaultsTimezoneLocale(t *testing.T) {
	server, done := newHouseholdServer(t)
	defer done()

	rec := httptest.NewRecorder()
	server.handleHousehold(rec, householdPUT(`{"address":"서울시 강남구"}`))
	if rec.Result().StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Result().StatusCode)
	}

	hh, err := GetHouseholdSnapshot(context.Background(), server)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if hh["address"] != "서울시 강남구" {
		t.Errorf("address=%q", hh["address"])
	}
	if hh["timezone"] != householdDefaultTimezone {
		t.Errorf("timezone default not applied: %q", hh["timezone"])
	}
	if hh["locale"] != householdDefaultLocale {
		t.Errorf("locale default not applied: %q", hh["locale"])
	}

	// Redis mirror must carry the defaults too (HSetNX path).
	mirror, err := GlobalRedis.client.HGetAll(context.Background(), householdStateKey).Result()
	if err != nil {
		t.Fatalf("redis hgetall: %v", err)
	}
	if mirror["timezone"] != householdDefaultTimezone || mirror["locale"] != householdDefaultLocale {
		t.Errorf("redis mirror missing defaults: %+v", mirror)
	}
}

// TestHousehold_ExplicitValuesNotDefaulted verifies provided timezone/locale win over defaults.
func TestHousehold_ExplicitValuesNotDefaulted(t *testing.T) {
	server, done := newHouseholdServer(t)
	defer done()

	rec := httptest.NewRecorder()
	server.handleHousehold(rec, householdPUT(`{"address":"부산","timezone":"America/New_York","locale":"en"}`))
	if rec.Result().StatusCode != http.StatusOK {
		t.Fatalf("got %d", rec.Result().StatusCode)
	}
	hh, _ := GetHouseholdSnapshot(context.Background(), server)
	if hh["timezone"] != "America/New_York" {
		t.Errorf("explicit tz overwritten by default: %q", hh["timezone"])
	}
	if hh["locale"] != "en" {
		t.Errorf("explicit locale overwritten by default: %q", hh["locale"])
	}
}

// TestHousehold_DefaultsDoNotClobberExisting verifies a later partial PUT does NOT reset a
// previously-set custom timezone back to the default (set-if-missing, not set-always).
func TestHousehold_DefaultsDoNotClobberExisting(t *testing.T) {
	server, done := newHouseholdServer(t)
	defer done()

	rec := httptest.NewRecorder()
	server.handleHousehold(rec, householdPUT(`{"timezone":"America/New_York"}`))
	if rec.Result().StatusCode != http.StatusOK {
		t.Fatalf("first PUT got %d", rec.Result().StatusCode)
	}
	rec2 := httptest.NewRecorder()
	server.handleHousehold(rec2, householdPUT(`{"address":"대전"}`))
	if rec2.Result().StatusCode != http.StatusOK {
		t.Fatalf("second PUT got %d", rec2.Result().StatusCode)
	}
	hh, _ := GetHouseholdSnapshot(context.Background(), server)
	if hh["timezone"] != "America/New_York" {
		t.Errorf("existing custom tz clobbered by default on partial PUT: %q", hh["timezone"])
	}
	if hh["address"] != "대전" {
		t.Errorf("address=%q", hh["address"])
	}
}

// TestHousehold_EmptyBodyRejected verifies a PUT with no fields is 400.
func TestHousehold_EmptyBodyRejected(t *testing.T) {
	server, done := newHouseholdServer(t)
	defer done()
	rec := httptest.NewRecorder()
	server.handleHousehold(rec, householdPUT(`{}`))
	if rec.Result().StatusCode != http.StatusBadRequest {
		t.Errorf("expected 400 for empty body, got %d", rec.Result().StatusCode)
	}
}

// TestHousehold_GetEmpty verifies GET on an unconfigured 세대 returns 200 {} (no defaults).
func TestHousehold_GetEmpty(t *testing.T) {
	server, done := newHouseholdServer(t)
	defer done()
	rec := httptest.NewRecorder()
	server.handleHousehold(rec, householdGET())
	if rec.Result().StatusCode != http.StatusOK {
		t.Fatalf("GET empty got %d", rec.Result().StatusCode)
	}
	var snap map[string]string
	if err := json.NewDecoder(rec.Result().Body).Decode(&snap); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(snap) != 0 {
		t.Errorf("expected empty snapshot, got %+v", snap)
	}
}

// TestHousehold_GetAfterPut verifies GET returns the prefill snapshot incl household_name.
func TestHousehold_GetAfterPut(t *testing.T) {
	server, done := newHouseholdServer(t)
	defer done()
	rec := httptest.NewRecorder()
	server.handleHousehold(rec, householdPUT(`{"household_name":"우리집","address":"대전","timezone":"Asia/Seoul","locale":"ko"}`))
	if rec.Result().StatusCode != http.StatusOK {
		t.Fatalf("PUT got %d", rec.Result().StatusCode)
	}
	rec2 := httptest.NewRecorder()
	server.handleHousehold(rec2, householdGET())
	if rec2.Result().StatusCode != http.StatusOK {
		t.Fatalf("GET got %d", rec2.Result().StatusCode)
	}
	var snap map[string]string
	if err := json.NewDecoder(rec2.Result().Body).Decode(&snap); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if snap["household_name"] != "우리집" || snap["address"] != "대전" || snap["locale"] != "ko" {
		t.Errorf("prefill snapshot wrong: %+v", snap)
	}
}

// TestHousehold_LatLonDerived verifies an address PUT derives lat/lon via Kakao and
// GET returns them (lat=y, lon=x — 뒤집힘 회귀 가드 at handler level).
func TestHousehold_LatLonDerived(t *testing.T) {
	server, done := newHouseholdServer(t)
	defer done()
	restore := stubKakao(t, kakaoPangyoResp)
	defer restore()

	rec := httptest.NewRecorder()
	server.handleHousehold(rec, householdPUT(`{"address":"경기도 성남시 수정구 창업로 43"}`))
	if rec.Result().StatusCode != http.StatusOK {
		t.Fatalf("PUT got %d", rec.Result().StatusCode)
	}
	hh, _ := GetHouseholdSnapshot(context.Background(), server)
	if hh["lat"] != "37.4117815481738" {
		t.Errorf("derived lat wrong: %q", hh["lat"])
	}
	if hh["lon"] != "127.096466506986" {
		t.Errorf("derived lon wrong: %q", hh["lon"])
	}
	// Redis 미러에도 파생값 전파(presence 소비 경로).
	mirror, _ := GlobalRedis.client.HGetAll(context.Background(), householdStateKey).Result()
	if mirror["lat"] == "" || mirror["lon"] == "" {
		t.Errorf("redis mirror missing derived coords: %+v", mirror)
	}
}

// TestHousehold_NoKakaoKeyDegrades verifies an address PUT without a key still succeeds
// (no lat/lon) — graceful degrade, 저장은 정상.
func TestHousehold_NoKakaoKeyDegrades(t *testing.T) {
	server, done := newHouseholdServer(t)
	defer done()
	// GlobalConfig.KakaoRESTKey 미설정(기본) → 파생 생략.
	rec := httptest.NewRecorder()
	server.handleHousehold(rec, householdPUT(`{"address":"서울"}`))
	if rec.Result().StatusCode != http.StatusOK {
		t.Fatalf("PUT got %d", rec.Result().StatusCode)
	}
	hh, _ := GetHouseholdSnapshot(context.Background(), server)
	if hh["address"] != "서울" {
		t.Errorf("address not saved: %q", hh["address"])
	}
	if _, ok := hh["lat"]; ok {
		t.Errorf("lat should be absent without key, got %q", hh["lat"])
	}
}

// TestHousehold_MethodNotAllowed verifies POST is 405.
func TestHousehold_MethodNotAllowed(t *testing.T) {
	server, done := newHouseholdServer(t)
	defer done()
	req := httptest.NewRequest(http.MethodPost, "/api/household", nil)
	req.Header.Set("X-User-Id", "u-1")
	req.Header.Set("X-User-Scopes", tykScopes("omnihub:resident"))
	rec := httptest.NewRecorder()
	server.handleHousehold(rec, req)
	if rec.Result().StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("expected 405, got %d", rec.Result().StatusCode)
	}
}

// decodeHouseholdPut reads the PUT 응답 본문(JSON) into a map.
func decodeHouseholdPut(t *testing.T, rec *httptest.ResponseRecorder) map[string]string {
	t.Helper()
	if rec.Result().StatusCode != http.StatusOK {
		t.Fatalf("PUT got %d (%s)", rec.Result().StatusCode, rec.Body.String())
	}
	var out map[string]string
	if err := json.NewDecoder(rec.Result().Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return out
}

// TestHousehold_GeocodeOutcomeReported verifies the PUT 응답이 파생 결과를 `geocode` 로
// 알린다 — 조용한 반쪽 성공(주소는 저장됐는데 lat/lon 은 없음) 방지가 목적이다.
// 저장 자체는 어느 결과에서도 성공해야 한다(비차단).
func TestHousehold_GeocodeOutcomeReported(t *testing.T) {
	t.Run("ok", func(t *testing.T) {
		server, done := newHouseholdServer(t)
		defer done()
		restore := stubKakao(t, kakaoPangyoResp)
		defer restore()

		rec := httptest.NewRecorder()
		server.handleHousehold(rec, householdPUT(`{"address":"경기도 성남시 수정구 창업로 43"}`))
		if got := decodeHouseholdPut(t, rec)["geocode"]; got != geocodeOK {
			t.Errorf("geocode=%q, want %q", got, geocodeOK)
		}
	})

	t.Run("skipped_no_key", func(t *testing.T) {
		server, done := newHouseholdServer(t)
		defer done()
		// 키 미설정(newHouseholdServer 기본) → 호출 자체를 시도하지 않는다.
		rec := httptest.NewRecorder()
		server.handleHousehold(rec, householdPUT(`{"address":"서울시 강남구"}`))
		body := decodeHouseholdPut(t, rec)
		if got := body["geocode"]; got != geocodeSkippedNoKey {
			t.Errorf("geocode=%q, want %q", got, geocodeSkippedNoKey)
		}
		// 저장은 정상이어야 한다(안내는 비차단).
		hh, _ := GetHouseholdSnapshot(context.Background(), server)
		if hh["address"] != "서울시 강남구" {
			t.Errorf("address not saved on degrade: %q", hh["address"])
		}
	})

	t.Run("failed", func(t *testing.T) {
		server, done := newHouseholdServer(t)
		defer done()
		// 키는 있으나 Kakao 가 미매칭 응답 → 파생 실패.
		restore := stubKakao(t, `{"documents":[],"meta":{"total_count":0}}`)
		defer restore()

		rec := httptest.NewRecorder()
		server.handleHousehold(rec, householdPUT(`{"address":"없는주소"}`))
		if got := decodeHouseholdPut(t, rec)["geocode"]; got != geocodeFailed {
			t.Errorf("geocode=%q, want %q", got, geocodeFailed)
		}
	})

	t.Run("주소 미제출이면 필드 부재", func(t *testing.T) {
		server, done := newHouseholdServer(t)
		defer done()
		rec := httptest.NewRecorder()
		server.handleHousehold(rec, householdPUT(`{"locale":"en"}`))
		if got, ok := decodeHouseholdPut(t, rec)["geocode"]; ok {
			t.Errorf("geocode should be absent without an address, got %q", got)
		}
	})
}
