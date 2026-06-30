package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

// 사각형 방(0,0)-(4,2) → centroid (2,1). space-A 에만 방이 매핑됨.
const testFloorplanJSON = `{
	"width": 12, "height": 8,
	"points": {"p1":{"x":0,"y":0},"p2":{"x":4,"y":0},"p3":{"x":4,"y":2},"p4":{"x":0,"y":2}},
	"walls": [], "doors": [],
	"rooms": [{"id":"r1","space_id":"space-A","corners":["p1","p2","p3","p4"]}]
}`

func TestRoomCentroidForSpace(t *testing.T) {
	// 매핑된 방 → 바운딩박스 중심.
	if x, y, ok := roomCentroidForSpace(testFloorplanJSON, "space-A"); !ok || x != 2 || y != 1 {
		t.Fatalf("space-A centroid: got (%v,%v) ok=%v, want (2,1) ok=true", x, y, ok)
	}
	// 매핑된 방 없음 → ok=false.
	if _, _, ok := roomCentroidForSpace(testFloorplanJSON, "space-B"); ok {
		t.Errorf("space-B has no room → expected ok=false")
	}
	// 파싱 실패 → ok=false.
	if _, _, ok := roomCentroidForSpace("not json", "space-A"); ok {
		t.Errorf("invalid JSON → expected ok=false")
	}
}

// TestAutoPlaceOnAssign: 공간 배정 시 placement 자동 생성(centroid)·기존 placement 보존·방 없는 공간 no-op.
func TestAutoPlaceOnAssign(t *testing.T) {
	mr, err := miniredis.Run()
	if err != nil {
		t.Fatalf("miniredis: %v", err)
	}
	defer mr.Close()
	GlobalRedis = &RedisService{client: redis.NewClient(&redis.Options{Addr: mr.Addr()})}
	db := newTestDB(t)
	s := &GatewayServer{db: db}
	ctx := context.Background()

	if _, err := db.Exec("INSERT INTO spaces (id, name) VALUES ('space-A','거실'),('space-B','침실')"); err != nil {
		t.Fatalf("seed spaces: %v", err)
	}
	if _, err := PutFloorplan(ctx, db, testFloorplanJSON); err != nil {
		t.Fatalf("put floorplan: %v", err)
	}

	placement := func(node string) (float64, float64, bool) {
		var x, y float64
		e := db.QueryRow("SELECT x, y FROM device_placement WHERE node_id = ?", node).Scan(&x, &y)
		return x, y, e == nil
	}

	// 1. 방이 있는 공간(space-A)에 배정 → centroid (2,1) 자동배치.
	w := httptest.NewRecorder()
	s.handleDevices(w, residentReq("PUT", "/api/devices/n1/1", `{"label":"거실등","space_id":"space-A"}`))
	if w.Code != http.StatusOK {
		t.Fatalf("assign n1: %d %s", w.Code, w.Body.String())
	}
	if x, y, ok := placement("n1"); !ok || x != 2 || y != 1 {
		t.Fatalf("n1 auto-placement: got (%v,%v) ok=%v, want (2,1)", x, y, ok)
	}

	// 2. 이미 배치된 기기를 재배정 → 기존 위치 보존(덮어쓰기 금지).
	if err := PutPlacement(ctx, db, "n1", 9, 9); err != nil {
		t.Fatalf("manual placement: %v", err)
	}
	w = httptest.NewRecorder()
	s.handleDevices(w, residentReq("PUT", "/api/devices/n1/1", `{"space_id":"space-A"}`))
	if w.Code != http.StatusOK {
		t.Fatalf("reassign n1: %d", w.Code)
	}
	if x, y, _ := placement("n1"); x != 9 || y != 9 {
		t.Errorf("existing placement must be preserved: got (%v,%v), want (9,9)", x, y)
	}

	// 3. 방이 없는 공간(space-B)에 배정 → placement 미생성(그리드 폴백).
	w = httptest.NewRecorder()
	s.handleDevices(w, residentReq("PUT", "/api/devices/n2/1", `{"label":"침실등","space_id":"space-B"}`))
	if w.Code != http.StatusOK {
		t.Fatalf("assign n2: %d", w.Code)
	}
	if _, _, ok := placement("n2"); ok {
		t.Errorf("space-B has no room → n2 must have no placement")
	}

	// 4. 라벨만 변경(공간 미지정) → 자동배치 트리거 안 함.
	w = httptest.NewRecorder()
	s.handleDevices(w, residentReq("PUT", "/api/devices/n3/1", `{"label":"이름만"}`))
	if w.Code != http.StatusOK {
		t.Fatalf("rename n3: %d", w.Code)
	}
	if _, _, ok := placement("n3"); ok {
		t.Errorf("label-only update must not auto-place")
	}
}
