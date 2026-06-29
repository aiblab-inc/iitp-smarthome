# floorplan-templates

평면도 템플릿 라이브러리 — **프론트 정적 자산**(3종 공유, `packages/device-canon`과 동일 패턴). bootstrap 공간 등록(setup §11-12 스텝3)의 "템플릿 선택" 경로가 소비한다. 정본 설계 = `design/frontend.md §13-7` · geometry JSON 계약 = `§13-1`.

> **2026-06-29 JSON 전용 개정.** 구 `{plan.svg, zones.json}` 2파일(정규화 0~1)을 **단일 `plan.json`**(CartesianData·**미터**)으로 통합. 이미지/SVG 업로드 모델 폐기 — §13-1 참조.

> **백엔드 무관.** 템플릿은 정적 파일일 뿐, Gateway는 모른다. 선택 시 프론트가 기존 라우트로 인스턴스화: ① `POST /api/spaces`(방별 `default_name` → 서버 발급 `space_id` 수신) ② `PUT /api/floorplan`(walls·doors·rooms[`default_name`→`space_id` 치환]을 geometry JSON으로 **원자 1콜** 저장).

## 구조
```
manifest.json              # 템플릿 목록(선택 UI용)
{id}/plan.json             # CartesianData(미터) — width·height·points·walls·doors·rooms
```

### `plan.json` 스키마 (= `packages/ui` `CartesianData` + 템플릿 메타)
```jsonc
{
  "id": "59-2bay-flat",
  "label": "59㎡ 2bay 판상형",
  "width": 8.0,                 // canvas 가로(미터)
  "height": 9.83,              // canvas 세로(미터)
  "points": { "p1": {"x":0,"y":0}, … },        // 공유 정점 풀(walls·rooms 참조)
  "walls":  [ {"id":"w1","from":"p1","to":"p2","thickness":0.15,"height":2.4}, … ],
  "doors":  [ {"id":"dr1","name":"현관","type":"swing","x":0.34,"y":0,"angle":90,"width":0.57}, … ],
  "rooms":  [ {"id":"room-1","default_name":"현관","corners":["p1","p2","p9","p8"]}, … ]
}
```

## 규약
- **좌표 = 미터**(정규화 0~1 폐기). `wall.thickness`·`wall.height`·`door.width` 등 물리량과 단위 일관(§13-1). 표시 종횡비는 `width`/`height`로 결정(앱 letterbox 매핑).
- **단일 원자 문서** — `walls`·`rooms`가 공유 `points` 풀을 참조하므로 한 파일로 저장(분할 금지, §13-6).
- **방 이름 = `default_name`** — 템플릿은 *프리셋 원본*. 인스턴스화 시 `POST /api/spaces`로 등록되어 세대주가 수정 가능(런타임 정본은 `spaces` 테이블, 저장된 floorplan doc엔 `space_id`만; §13-1).
- **`walls` = 벽 선분, 개구부 = 벽 부재** — 문/개방 통로는 해당 위치에 벽 선분이 없는 것으로 표현. `doors`는 그 위에 스윙/슬라이딩 표식을 얹는 선택 오버레이(`(x,y)`=hinge, `angle`=도, swing 패널 local −y).
- **자체 제작** — 분양 평면도(저작물) 복제 금지. 흔한 아키타입을 스키매틱(방 polygon + 문 갭)으로 직접 작도.
- **방 영역 = polygon `corners[]`**(공유 points 참조) — 사각/L자 등 임의 형상. 세대주가 선택 후 이름·영역 수정 가능.

## 아키타입 (계획 5종)
| id | 라벨 | 상태 |
|---|---|---|
| `84-3bay-flat` | 84㎡ 3bay 판상형 | ✅ (검증용 1종) |
| `59-2bay-flat` | 59㎡ 2bay 판상형 | ✅ |
| `84-4bay-flat` | 84㎡ 4bay 판상형 | ⬜ |
| `74-3bay-flat` | 74㎡ 3bay 판상형 | ⬜ |
| `84-tower` | 84㎡ 타워형 | ⬜ |
