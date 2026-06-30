package main

import (
	"context"
	"encoding/json"
)

// 배정 시 centroid 핀 자동배치 (frontend.md §12-3 A·§594 ④, 2026-06-30, 모바일 옵션 A).
//
// 모바일은 평면도를 렌더하지 않고 공간 "배정"만 한다(제어·조직화의 본질=label+space, placement는
// 순수 시각 enhancement). 그럼에도 사용자가 원하는 "기기가 평면도에 놓인" 결과를 주기 위해, 기기가
// 공간에 배정될 때 그 공간에 평면도 방이 존재하고 placement 가 없으면 방 중심(centroid)에 핀을
// 자동 생성한다. 이 seam 은 서버측(Gateway)에 두어 client-agnostic 으로 동작한다 — 평면도를 계산하지
// 않는 모바일도 배정 PUT 만으로 월패드/웹 평면도에 기기가 등장한다(핀의 소비자=월패드/웹).
//
// ①(웹 PinPlacement 의 "핀 드롭→공간 자동배정", 클라 UX)의 역방향(공간 배정→핀 자동배치, 서버 seam).

// roomCentroidForSpace 는 평면도 geometry JSON 에서 spaceID 에 매핑된 방을 찾아 corner 점들의
// 바운딩박스 중심(웹 roomCentroid 와 동일식: (min+max)/2)을 반환한다. 매핑 방·유효 corner 가
// 없으면 ok=false.
func roomCentroidForSpace(floorplanJSON, spaceID string) (x, y float64, ok bool) {
	var fp struct {
		Points map[string]struct {
			X float64 `json:"x"`
			Y float64 `json:"y"`
		} `json:"points"`
		Rooms []struct {
			SpaceID string   `json:"space_id"`
			Corners []string `json:"corners"`
		} `json:"rooms"`
	}
	if err := json.Unmarshal([]byte(floorplanJSON), &fp); err != nil {
		return 0, 0, false
	}
	for _, room := range fp.Rooms {
		if room.SpaceID != spaceID {
			continue
		}
		var minX, minY, maxX, maxY float64
		n := 0
		for _, pid := range room.Corners {
			p, exists := fp.Points[pid]
			if !exists {
				continue
			}
			if n == 0 {
				minX, maxX, minY, maxY = p.X, p.X, p.Y, p.Y
			} else {
				if p.X < minX {
					minX = p.X
				}
				if p.X > maxX {
					maxX = p.X
				}
				if p.Y < minY {
					minY = p.Y
				}
				if p.Y > maxY {
					maxY = p.Y
				}
			}
			n++
		}
		if n == 0 {
			return 0, 0, false // 방은 있으나 유효 corner 없음
		}
		return (minX + maxX) / 2, (minY + maxY) / 2, true
	}
	return 0, 0, false
}

// autoPlaceAtCentroid 는 기기가 공간에 배정될 때(handleDevices PUT) placement 가 없고 그 공간에
// 평면도 방이 있으면 방 centroid 에 핀을 자동 생성한다. best-effort: 평면도/방 없음·이미 배치됨·
// 파싱/DB 실패는 모두 조용히 no-op(배정 자체는 이미 성공했으므로 사용자 흐름을 막지 않는다).
//
// 이미 배치된 기기는 수동(또는 기존 자동) 위치를 보존하기 위해 덮어쓰지 않는다(§594 ④ "placement 가
// 없으면"). 공간을 옮긴 기기의 핀을 새 방으로 이동시키려면 넓은 화면(월패드/웹)에서 다시 끌면 된다.
func (s *GatewayServer) autoPlaceAtCentroid(ctx context.Context, nodeID, spaceID string) {
	if spaceID == "" {
		return // 미지정으로의 배정은 자동배치 대상 아님
	}
	// 이미 배치됨 → 보존(덮어쓰기 금지).
	var placed int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM device_placement WHERE node_id = ?", nodeID).Scan(&placed); err != nil || placed > 0 {
		return
	}
	data, _, found, err := GetFloorplan(ctx, s.db)
	if err != nil || !found {
		return // 평면도 없음 → 그리드 폴백(자동배치 불가)
	}
	cx, cy, okc := roomCentroidForSpace(data, spaceID)
	if !okc {
		return // 그 공간에 매핑된 방 없음
	}
	if err := PutPlacement(ctx, s.db, nodeID, cx, cy); err != nil {
		log.Warn("auto-centroid placement failed (best-effort)", "node_id", nodeID, "space_id", spaceID, "err", err)
		return
	}
	// placement-scope live-bound 신호 → 대시보드(월패드/웹)가 핀만 refetch(§13-6).
	publishFloorplanChanged(ctx, FloorplanChangedMsg{Type: "floorplan_changed", Scope: "placement", NodeID: nodeID, Action: "set"})
	log.Info("auto-placed device pin at room centroid", "node_id", nodeID, "space_id", spaceID, "event", "device.auto_placed")
}
