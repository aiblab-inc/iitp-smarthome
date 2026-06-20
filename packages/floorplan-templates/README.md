# floorplan-templates

평면도 템플릿 라이브러리 — **프론트 정적 자산**(3종 공유, `packages/device-canon`과 동일 패턴). bootstrap 공간 등록(setup §11-12 스텝3)의 "템플릿 선택" 경로가 소비한다. 정본 설계 = `design/frontend.md §13-7` · 이미지 계약 = `§13-1`.

> **백엔드 무관.** 템플릿은 정적 파일일 뿐, Gateway는 모른다. 선택 시 프론트가 기존 라우트(`PUT /api/floorplan`→BLOB · `POST /api/spaces` · `PUT /api/spaces/{id}/geometry`)로 인스턴스화한다.

## 구조
```
manifest.json              # 템플릿 목록(선택 UI용)
{id}/plan.svg              # 투명 배경 · stroke=currentColor · 선(벽) geometry만(텍스트 없음)
{id}/zones.json            # { id, label, aspect, zones:[{default_name, x, y, w, h}] }
```

## 규약
- **좌표 정규화 0~1** (`zones.json`) — `plan.svg`의 viewBox 비율과 일치. `aspect` = viewBox 가로/세로(앱이 letterbox 좌표 매핑에 사용).
- **plan.svg = 선 geometry만** — 방 이름/라벨은 앱이 `default_name`(또는 세대주 수정 label)로 렌더(§13-1). `fill="none"`·`stroke="currentColor"`로 테마 재색칠.
- **자체 제작** — 분양 평면도(저작물) 복제 금지. 흔한 아키타입을 스키매틱(방 사각형 + 문 갭)으로 직접 드로잉.
- **방 영역 = 사각 bbox** — 세대주가 선택 후 이름·영역 수정 가능(템플릿은 *프리셋 원본*, 인스턴스는 세대 소유).

## 아키타입 (계획 5종)
| id | 라벨 | 상태 |
|---|---|---|
| `84-3bay-flat` | 84㎡ 3bay 판상형 | ✅ (검증용 1종) |
| `59-2bay-flat` | 59㎡ 2bay 판상형 | ⬜ |
| `84-4bay-flat` | 84㎡ 4bay 판상형 | ⬜ |
| `74-3bay-flat` | 74㎡ 3bay 판상형 | ⬜ |
| `84-tower` | 84㎡ 타워형 | ⬜ |
