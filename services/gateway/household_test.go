package main

import (
	"context"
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
	GlobalConfig = &Config{DBPath: filepath.Join(tempDir, "gw.db"), MockAuth: false}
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
	req.Header.Set("X-User-Scopes", `["omnihub:resident"]`)
	return req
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
