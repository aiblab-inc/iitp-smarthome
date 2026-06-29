package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

// TestInitDatabaseAndMigrations verifies that DB initialization is idempotent
// and creates all required tables with correct schemas.
func TestInitDatabaseAndMigrations(t *testing.T) {
	// Create isolated temp dir for database testing
	tempDir, err := os.MkdirTemp("", "omnihub_db_test_*")
	if err != nil {
		t.Fatalf("failed to create temp directory: %v", err)
	}
	defer os.RemoveAll(tempDir)

	// Mock config
	GlobalConfig = &Config{
		DBPath: filepath.Join(tempDir, "gateway_test.db"),
	}

	// 1. First initialization (creates tables)
	db, err := InitDatabase()
	if err != nil {
		t.Fatalf("first InitDatabase failed: %v", err)
	}

	// Verify WAL mode setting
	var journalMode string
	err = db.QueryRow("PRAGMA journal_mode;").Scan(&journalMode)
	if err != nil {
		t.Errorf("failed to check journal mode: %v", err)
	}
	if journalMode != "wal" {
		t.Errorf("expected journal mode wal, got %s", journalMode)
	}

	// Verify table structures exist
	var exists int
	err = db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='spaces'").Scan(&exists)
	if err != nil || exists != 1 {
		t.Errorf("spaces table was not created")
	}

	err = db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='device_registrations'").Scan(&exists)
	if err != nil || exists != 1 {
		t.Errorf("device_registrations table was not created")
	}
	db.Close()

	// 2. Second initialization (idempotency milestone - should pass with zero errors)
	db2, err := InitDatabase()
	if err != nil {
		t.Fatalf("second InitDatabase (idempotency check) failed: %v", err)
	}
	db2.Close()
}

// TestTransactionRollbackOnRedisFailure verifies the 'Atomic Integrity Safeguard':
// If SQLite insert succeeds but Redis mirroring fails, the SQLite transaction MUST rollback.
func TestTransactionRollbackOnRedisFailure(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "omnihub_rollback_test_*")
	if err != nil {
		t.Fatalf("failed to create temp directory: %v", err)
	}
	defer os.RemoveAll(tempDir)

	GlobalConfig = &Config{
		DBPath: filepath.Join(tempDir, "gateway_test.db"),
	}

	db, err := InitDatabase()
	if err != nil {
		t.Fatalf("failed to init database: %v", err)
	}
	defer db.Close()

	// Force GlobalRedis to be nil or misconfigured to guarantee a Redis operation failure
	GlobalRedis = &RedisService{client: nil} // Will trigger panic/nil pointer dereference or error inside go-redis, which returns error

	ctx := context.Background()
	testSpaceID := "space-test-001"
	testSpaceName := "테스트 안방"

	// Executing CreateSpaceTx. This should fail due to Redis HSET error and trigger transaction rollback.
	err = CreateSpaceTx(ctx, db, testSpaceID, testSpaceName)
	if err == nil {
		t.Fatalf("expected CreateSpaceTx to fail due to Redis offline, but it returned no error")
	}
	t.Logf("CreateSpaceTx failed as expected with message: %v", err)

	// Verify that SQLite space was rolled back and DOES NOT exist in database
	var count int
	err = db.QueryRow("SELECT COUNT(*) FROM spaces WHERE id = ?", testSpaceID).Scan(&count)
	if err != nil {
		t.Fatalf("failed to query spaces table: %v", err)
	}

	if count != 0 {
		t.Errorf("Atomic integrity violated! Space '%s' was stored in SQLite despite Redis mirroring failure", testSpaceID)
	} else {
		t.Log("Atomic integrity preserved: SQLite transaction successfully rolled back upon Redis failure.")
	}
}

// TestDeviceTypeSnapshotRoundTrip verifies the D25 §25.3 device_type column exists (migration v7)
// and round-trips through GetHomeProfileSnapshot (SQLite read path — no Redis required).
func TestDeviceTypeSnapshotRoundTrip(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "omnihub_devtype_test_*")
	if err != nil {
		t.Fatalf("failed to create temp directory: %v", err)
	}
	defer os.RemoveAll(tempDir)

	GlobalConfig = &Config{
		DBPath: filepath.Join(tempDir, "gateway_test.db"),
	}

	db, err := InitDatabase()
	if err != nil {
		t.Fatalf("failed to init database: %v", err)
	}
	defer db.Close()

	// Insert a registration carrying a Matter Device Type ID directly (bypassing the
	// Redis-coupled AssignDeviceTx). A failure here means the device_type column is missing.
	const wantType int32 = 514 // WindowCovering device_type (0x0202) — cluster_id 공간 아님
	_, err = db.Exec(
		`REPLACE INTO device_registrations (node_id, ep, label, space_id, device_type) VALUES (?, ?, ?, ?, ?)`,
		"node-blind-1", 1, "거실 블라인드", "space-living", wantType)
	if err != nil {
		t.Fatalf("insert with device_type failed (migration v7 column missing?): %v", err)
	}

	snap, err := GetHomeProfileSnapshot(context.Background(), db)
	if err != nil {
		t.Fatalf("GetHomeProfileSnapshot failed: %v", err)
	}

	var gotType int32 = -1
	for _, r := range snap.DeviceRegistrations {
		if r.NodeId == "node-blind-1" {
			gotType = r.GetDeviceType()
		}
	}
	if gotType == -1 {
		t.Fatalf("registration 'node-blind-1' not returned by GetHomeProfileSnapshot")
	}
	if gotType != wantType {
		t.Errorf("device_type round-trip mismatch: want %d, got %d", wantType, gotType)
	}
}

// TestParseDeviceTypeFromCatalog verifies the heart of the D25 §25.3 snapshot — extracting the
// per-endpoint Matter Device Type ID from a raw unassigned catalog JSON (services/matter/index.js
// buildCatalog 형태). Pure function, no Redis required.
func TestParseDeviceTypeFromCatalog(t *testing.T) {
	// Mirrors buildCatalog output: { node_id, info, availability, endpoints:[{ep,device_type,clusters}] }
	const raw = `{
		"node_id": "node-1",
		"info": {"vendor_name": "Acme"},
		"availability": "online",
		"endpoints": [
			{"ep": 0, "device_type": 22, "clusters": [{"cl": 29}]},
			{"ep": 1, "device_type": 514, "clusters": [{"cl": 258}]}
		]
	}`

	cases := []struct {
		name string
		ep   int32
		want int32
	}{
		{"matched endpoint returns its device_type", 1, 514},
		{"root endpoint", 0, 22},
		{"absent endpoint degrades to 0 (canon-miss)", 9, 0},
	}
	for _, c := range cases {
		got, err := parseDeviceTypeFromCatalog(raw, c.ep)
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", c.name, err)
		}
		if got != c.want {
			t.Errorf("%s: ep=%d want device_type %d, got %d", c.name, c.ep, c.want, got)
		}
	}

	// Malformed JSON must surface an error (not silently snapshot a wrong type).
	if _, err := parseDeviceTypeFromCatalog("{not json", 1); err == nil {
		t.Errorf("expected error for malformed catalog JSON, got nil")
	}
}

// TestDeviceAssignmentRollbackOnRedisFailure verifies rollback for device assignment when Redis fails
func TestDeviceAssignmentRollbackOnRedisFailure(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "omnihub_rollback_device_test_*")
	if err != nil {
		t.Fatalf("failed to create temp directory: %v", err)
	}
	defer os.RemoveAll(tempDir)

	GlobalConfig = &Config{
		DBPath: filepath.Join(tempDir, "gateway_test.db"),
	}

	db, err := InitDatabase()
	if err != nil {
		t.Fatalf("failed to init database: %v", err)
	}
	defer db.Close()

	// Force Redis offline
	GlobalRedis = &RedisService{client: nil}

	ctx := context.Background()
	nodeID := "node-test-0001"
	var ep int32 = 1

	err = AssignDeviceTx(ctx, db, nodeID, ep, "테스트 조명", "space-01")
	if err == nil {
		t.Fatalf("expected AssignDeviceTx to fail due to Redis offline, but it returned no error")
	}

	// Verify that SQLite device registration was rolled back
	var count int
	err = db.QueryRow("SELECT COUNT(*) FROM device_registrations WHERE node_id = ? AND ep = ?", nodeID, ep).Scan(&count)
	if err != nil {
		t.Fatalf("failed to query device_registrations table: %v", err)
	}

	if count != 0 {
		t.Errorf("Atomic integrity violated! Device registration was stored in SQLite despite Redis mirroring failure")
	} else {
		t.Log("Device assignment transaction successfully rolled back upon Redis failure.")
	}
}

// newTestDB spins up an isolated migrated SQLite (no Redis) for the floorplan/placement/guard tests.
func newTestDB(t *testing.T) *sql.DB {
	t.Helper()
	tempDir, err := os.MkdirTemp("", "omnihub_fp_test_*")
	if err != nil {
		t.Fatalf("failed to create temp directory: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(tempDir) })
	GlobalConfig = &Config{DBPath: filepath.Join(tempDir, "gateway_test.db")}
	db, err := InitDatabase()
	if err != nil {
		t.Fatalf("failed to init database: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// TestFloorplanRoundTrip verifies migration v10 floorplan table + PutFloorplan/GetFloorplan/DeleteFloorplan
// round-trip incl. atomic version increment on replace (frontend.md §13-6, no Redis path).
func TestFloorplanRoundTrip(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()

	// 1. unset → found=false
	if _, _, found, err := GetFloorplan(ctx, db); err != nil || found {
		t.Fatalf("expected no floorplan initially; found=%v err=%v", found, err)
	}

	// 2. PUT → version 1, GET round-trips byte-exact
	doc := `{"width":8,"height":9.83,"points":{},"walls":[],"doors":[],"rooms":[]}`
	v, err := PutFloorplan(ctx, db, doc)
	if err != nil || v != 1 {
		t.Fatalf("PutFloorplan v1: v=%d err=%v", v, err)
	}
	data, ver, found, err := GetFloorplan(ctx, db)
	if err != nil || !found || ver != 1 || data != doc {
		t.Fatalf("GetFloorplan mismatch: found=%v ver=%d err=%v data=%s", found, ver, err, data)
	}

	// 3. PUT again → atomic replace, version increments to 2
	doc2 := `{"width":11.5,"height":8.28,"points":{},"walls":[],"doors":[],"rooms":[]}`
	v2, err := PutFloorplan(ctx, db, doc2)
	if err != nil || v2 != 2 {
		t.Fatalf("PutFloorplan v2: v=%d err=%v", v2, err)
	}
	data2, ver2, _, _ := GetFloorplan(ctx, db)
	if ver2 != 2 || data2 != doc2 {
		t.Fatalf("expected v2 doc2, got ver=%d data=%s", ver2, data2)
	}

	// 4. DELETE → found=false again (grid fallback)
	if err := DeleteFloorplan(ctx, db); err != nil {
		t.Fatalf("DeleteFloorplan: %v", err)
	}
	if _, _, found, _ := GetFloorplan(ctx, db); found {
		t.Fatalf("expected no floorplan after delete")
	}
}

// TestPlacementRoundTrip verifies device_placement upsert + delete (frontend.md §13-6).
func TestPlacementRoundTrip(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()

	if err := PutPlacement(ctx, db, "node-1", 1.5, 2.5); err != nil {
		t.Fatalf("PutPlacement: %v", err)
	}
	var x, y float64
	if err := db.QueryRow("SELECT x, y FROM device_placement WHERE node_id = ?", "node-1").Scan(&x, &y); err != nil {
		t.Fatalf("read placement: %v", err)
	}
	if x != 1.5 || y != 2.5 {
		t.Errorf("placement mismatch: got (%v,%v) want (1.5,2.5)", x, y)
	}

	// upsert (same node) overwrites
	if err := PutPlacement(ctx, db, "node-1", 3.0, 4.0); err != nil {
		t.Fatalf("PutPlacement upsert: %v", err)
	}
	_ = db.QueryRow("SELECT x, y FROM device_placement WHERE node_id = ?", "node-1").Scan(&x, &y)
	if x != 3.0 || y != 4.0 {
		t.Errorf("upsert failed: got (%v,%v) want (3,4)", x, y)
	}

	if err := DeletePlacement(ctx, db, "node-1"); err != nil {
		t.Fatalf("DeletePlacement: %v", err)
	}
	var cnt int
	_ = db.QueryRow("SELECT COUNT(*) FROM device_placement WHERE node_id = ?", "node-1").Scan(&cnt)
	if cnt != 0 {
		t.Errorf("placement should be removed, count=%d", cnt)
	}
}

// TestGetAllPlacements verifies bulk read of device_placement (GET /api/placements, §13-6).
func TestGetAllPlacements(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()

	// empty → empty slice (not nil) → JSON [] → 그리드 폴백
	got, err := GetAllPlacements(ctx, db)
	if err != nil {
		t.Fatalf("GetAllPlacements empty: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("empty: want 0 placements, got %d", len(got))
	}

	if err := PutPlacement(ctx, db, "node-2", 2.0, 3.0); err != nil {
		t.Fatalf("PutPlacement node-2: %v", err)
	}
	if err := PutPlacement(ctx, db, "node-1", 1.0, 1.5); err != nil {
		t.Fatalf("PutPlacement node-1: %v", err)
	}
	got, err = GetAllPlacements(ctx, db)
	if err != nil {
		t.Fatalf("GetAllPlacements: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("want 2 placements, got %d", len(got))
	}
	// ORDER BY node_id → node-1 먼저
	if got[0].NodeID != "node-1" || got[0].X != 1.0 || got[0].Y != 1.5 {
		t.Errorf("placement[0] mismatch: %+v", got[0])
	}
	if got[1].NodeID != "node-2" || got[1].X != 2.0 || got[1].Y != 3.0 {
		t.Errorf("placement[1] mismatch: %+v", got[1])
	}
}

// TestHandlePlacementsHTTP exercises GET /api/placements (auth + JSON shape + empty → [] + 405).
func TestHandlePlacementsHTTP(t *testing.T) {
	db := newTestDB(t)
	s := &GatewayServer{db: db}

	// empty → 200, placements: [] (not null — 클라 안정 이터레이션)
	w := httptest.NewRecorder()
	s.handlePlacements(w, residentReq("GET", "/api/placements", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("GET empty: want 200, got %d body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		Placements []Placement `json:"placements"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v body=%s", err, w.Body.String())
	}
	if resp.Placements == nil {
		t.Errorf("placements should be [] (not null) when empty")
	}

	// seed + GET → 핀 반환
	if err := PutPlacement(context.Background(), db, "node-1", 3.25, 4.5); err != nil {
		t.Fatalf("PutPlacement: %v", err)
	}
	w = httptest.NewRecorder()
	s.handlePlacements(w, residentReq("GET", "/api/placements", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("GET present: want 200, got %d", w.Code)
	}
	resp.Placements = nil
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	if len(resp.Placements) != 1 || resp.Placements[0].NodeID != "node-1" || resp.Placements[0].X != 3.25 {
		t.Errorf("GET present: unexpected placements %+v", resp.Placements)
	}

	// non-GET → 405
	w = httptest.NewRecorder()
	s.handlePlacements(w, residentReq("POST", "/api/placements", ""))
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: want 405, got %d", w.Code)
	}
}

// TestDeleteSpaceGuard verifies the G1 guard (frontend.md §13-6): a space with assigned devices
// cannot be deleted (ErrSpaceHasDevices); once devices are reassigned away, deletion succeeds.
func TestDeleteSpaceGuard(t *testing.T) {
	db := newTestDB(t)
	// best-effort Redis after commit is nil-guarded (no panic in the success path's goroutine).
	GlobalRedis = &RedisService{client: nil}
	ctx := context.Background()

	if _, err := db.Exec("INSERT INTO spaces (id, name) VALUES (?, ?)", "space-g", "거실"); err != nil {
		t.Fatalf("seed space: %v", err)
	}
	if _, err := db.Exec(
		"REPLACE INTO device_registrations (node_id, ep, label, space_id, device_type) VALUES (?, ?, ?, ?, ?)",
		"n1", 1, "조명", "space-g", 0); err != nil {
		t.Fatalf("seed device: %v", err)
	}

	// assigned device present → delete rejected, space survives
	if err := DeleteSpaceTx(ctx, db, "space-g"); !errors.Is(err, ErrSpaceHasDevices) {
		t.Fatalf("expected ErrSpaceHasDevices, got %v", err)
	}
	var cnt int
	_ = db.QueryRow("SELECT COUNT(*) FROM spaces WHERE id = ?", "space-g").Scan(&cnt)
	if cnt != 1 {
		t.Fatalf("space must survive a rejected delete, count=%d", cnt)
	}

	// reassign the device away → space now deletable
	if _, err := db.Exec("UPDATE device_registrations SET space_id = ? WHERE node_id = ?", "space-other", "n1"); err != nil {
		t.Fatalf("reassign device: %v", err)
	}
	if err := DeleteSpaceTx(ctx, db, "space-g"); err != nil {
		t.Fatalf("expected delete to succeed after reassign, got %v", err)
	}
	_ = db.QueryRow("SELECT COUNT(*) FROM spaces WHERE id = ?", "space-g").Scan(&cnt)
	if cnt != 0 {
		t.Errorf("space should be deleted after reassign, count=%d", cnt)
	}
}

// resident injects Tyk-style identity headers (단위검증 = Tyk 헤더 주입, CLAUDE.md 인증 규격).
func residentReq(method, path, body string) *http.Request {
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, path, nil)
	} else {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
	}
	r.Header.Set("X-User-Id", "u1")
	r.Header.Set("X-User-Scopes", "omnihub:resident")
	return r
}

// TestHandleFloorplanHTTP exercises the HTTP layer end-to-end (auth gating + JSON shape + validation).
// Key checks: (a) GET returns `data` as a real OBJECT via json.RawMessage (no string-in-string double
// encode), (b) scope gating, (c) lightweight width/height validation, (d) version surfaced.
func TestHandleFloorplanHTTP(t *testing.T) {
	db := newTestDB(t)
	s := &GatewayServer{db: db}

	// GET when absent → 404 (frontend falls back to grid)
	w := httptest.NewRecorder()
	s.handleFloorplan(w, residentReq("GET", "/api/floorplan", ""))
	if w.Code != http.StatusNotFound {
		t.Fatalf("GET absent: want 404, got %d", w.Code)
	}

	// PUT valid geometry → 200
	doc := `{"width":8,"height":9.83,"points":{"p1":{"x":0,"y":0}},"walls":[],"doors":[],"rooms":[]}`
	w = httptest.NewRecorder()
	s.handleFloorplan(w, residentReq("PUT", "/api/floorplan", doc))
	if w.Code != http.StatusOK {
		t.Fatalf("PUT valid: want 200, got %d body=%s", w.Code, w.Body.String())
	}

	// GET → 200, data is an OBJECT (not a JSON-encoded string), version=1
	w = httptest.NewRecorder()
	s.handleFloorplan(w, residentReq("GET", "/api/floorplan", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("GET present: want 200, got %d", w.Code)
	}
	var resp struct {
		Data    map[string]any `json:"data"`
		Version int            `json:"version"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("GET response: data not a JSON object (double-encoded?): %v body=%s", err, w.Body.String())
	}
	if resp.Version != 1 {
		t.Errorf("version: want 1, got %d", resp.Version)
	}
	if resp.Data["width"] != float64(8) {
		t.Errorf("data.width: want 8, got %v", resp.Data["width"])
	}

	// PUT invalid (width=0) → 400
	w = httptest.NewRecorder()
	s.handleFloorplan(w, residentReq("PUT", "/api/floorplan", `{"width":0,"height":5}`))
	if w.Code != http.StatusBadRequest {
		t.Errorf("PUT invalid width: want 400, got %d", w.Code)
	}

	// GET without resident scope → 403
	w = httptest.NewRecorder()
	noScope := httptest.NewRequest("GET", "/api/floorplan", nil)
	noScope.Header.Set("X-User-Id", "u1") // no X-User-Scopes
	s.handleFloorplan(w, noScope)
	if w.Code != http.StatusForbidden {
		t.Errorf("GET without scope: want 403, got %d", w.Code)
	}
}

// TestHandlePlacementDispatch verifies the routing-collision fix: PUT /api/devices/{node}/placement
// is dispatched by handleDevices to handlePlacement (NOT mis-parsed as the assign route {node}/{ep}).
func TestHandlePlacementDispatch(t *testing.T) {
	db := newTestDB(t)
	s := &GatewayServer{db: db}

	// PUT placement via handleDevices → 200 (early dispatch before the numeric-ep assign branch)
	w := httptest.NewRecorder()
	s.handleDevices(w, residentReq("PUT", "/api/devices/node-1/placement", `{"x":1.5,"y":2.5}`))
	if w.Code != http.StatusOK {
		t.Fatalf("PUT placement: want 200, got %d body=%s", w.Code, w.Body.String())
	}
	var x, y float64
	if err := db.QueryRow("SELECT x, y FROM device_placement WHERE node_id = ?", "node-1").Scan(&x, &y); err != nil {
		t.Fatalf("placement not persisted: %v", err)
	}
	if x != 1.5 || y != 2.5 {
		t.Errorf("placement: got (%v,%v) want (1.5,2.5)", x, y)
	}

	// DELETE placement → 200, row gone
	w = httptest.NewRecorder()
	s.handleDevices(w, residentReq("DELETE", "/api/devices/node-1/placement", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("DELETE placement: want 200, got %d", w.Code)
	}
	var cnt int
	_ = db.QueryRow("SELECT COUNT(*) FROM device_placement WHERE node_id = ?", "node-1").Scan(&cnt)
	if cnt != 0 {
		t.Errorf("placement should be removed, count=%d", cnt)
	}
}

// TestFloorplanPublishesLiveBound verifies §13-6 Stage 1: a successful PUT /api/floorplan publishes
// a floorplan_changed signal (scope/version/action) on the Redis channel that the WS bridge fans out.
func TestFloorplanPublishesLiveBound(t *testing.T) {
	mr, err := miniredis.Run()
	if err != nil {
		t.Fatalf("miniredis: %v", err)
	}
	defer mr.Close()
	GlobalRedis = &RedisService{client: redis.NewClient(&redis.Options{Addr: mr.Addr()})}
	s := &GatewayServer{db: newTestDB(t)}

	sub := GlobalRedis.client.Subscribe(context.Background(), RedisChannelFloorplanChanged)
	defer sub.Close()
	if _, err := sub.Receive(context.Background()); err != nil { // 구독 확정 대기
		t.Fatalf("subscribe: %v", err)
	}
	ch := sub.Channel()

	w := httptest.NewRecorder()
	s.handleFloorplan(w, residentReq("PUT", "/api/floorplan",
		`{"width":8,"height":9.8,"points":{},"walls":[],"doors":[],"rooms":[]}`))
	if w.Code != http.StatusOK {
		t.Fatalf("PUT: %d %s", w.Code, w.Body.String())
	}

	select {
	case m := <-ch:
		var evt FloorplanChangedMsg
		if err := json.Unmarshal([]byte(m.Payload), &evt); err != nil {
			t.Fatalf("decode floorplan_changed: %v (payload=%s)", err, m.Payload)
		}
		if evt.Type != "floorplan_changed" || evt.Scope != "geometry" || evt.Version != 1 || evt.Action != "save" {
			t.Errorf("unexpected signal: %+v", evt)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("PUT /api/floorplan did not publish floorplan_changed (§13-6 Stage 1)")
	}
}

// TestHandleDevicePartialUpdate verifies label·space partial update on PUT /api/devices/{node}/{ep}:
// move(space only)=라벨 유지, rename(label only)=공간 유지, 둘 다 누락=400.
func TestHandleDevicePartialUpdate(t *testing.T) {
	mr, err := miniredis.Run()
	if err != nil {
		t.Fatalf("miniredis: %v", err)
	}
	defer mr.Close()
	GlobalRedis = &RedisService{client: redis.NewClient(&redis.Options{Addr: mr.Addr()})}
	db := newTestDB(t)
	s := &GatewayServer{db: db}
	if _, err := db.Exec("INSERT INTO spaces (id, name) VALUES ('space-A','거실'),('space-B','침실')"); err != nil {
		t.Fatalf("seed spaces: %v", err)
	}

	readReg := func() (string, string) {
		var l, sp string
		_ = db.QueryRow("SELECT label, space_id FROM device_registrations WHERE node_id = ? AND ep = ?", "n1", 1).Scan(&l, &sp)
		return l, sp
	}

	// 1. 최초 전체 배정(이름+공간)
	w := httptest.NewRecorder()
	s.handleDevices(w, residentReq("PUT", "/api/devices/n1/1", `{"label":"거실등","space_id":"space-A"}`))
	if w.Code != http.StatusOK {
		t.Fatalf("assign: %d %s", w.Code, w.Body.String())
	}
	if l, sp := readReg(); l != "거실등" || sp != "space-A" {
		t.Fatalf("after assign: got %q/%q", l, sp)
	}

	// 2. 이동(공간만) — 라벨 유지
	w = httptest.NewRecorder()
	s.handleDevices(w, residentReq("PUT", "/api/devices/n1/1", `{"space_id":"space-B"}`))
	if w.Code != http.StatusOK {
		t.Fatalf("move: %d %s", w.Code, w.Body.String())
	}
	if l, sp := readReg(); l != "거실등" || sp != "space-B" {
		t.Errorf("after move (label must be kept): got %q/%q", l, sp)
	}

	// 3. 이름 변경(라벨만) — 공간 유지
	w = httptest.NewRecorder()
	s.handleDevices(w, residentReq("PUT", "/api/devices/n1/1", `{"label":"안방등"}`))
	if w.Code != http.StatusOK {
		t.Fatalf("rename: %d %s", w.Code, w.Body.String())
	}
	if l, sp := readReg(); l != "안방등" || sp != "space-B" {
		t.Errorf("after rename (space must be kept): got %q/%q", l, sp)
	}

	// 4. 둘 다 누락 → 400
	w = httptest.NewRecorder()
	s.handleDevices(w, residentReq("PUT", "/api/devices/n1/1", `{}`))
	if w.Code != http.StatusBadRequest {
		t.Errorf("empty body: want 400, got %d", w.Code)
	}

	// 5. 빈 label → 400
	w = httptest.NewRecorder()
	s.handleDevices(w, residentReq("PUT", "/api/devices/n1/1", `{"label":""}`))
	if w.Code != http.StatusBadRequest {
		t.Errorf("empty label: want 400, got %d", w.Code)
	}
}
