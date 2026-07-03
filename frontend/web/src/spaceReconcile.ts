// setup 마법사 step4 공간 reconcile 순수 로직(frontend.md §11-12 멱등).
// 네트워크 호출과 분리해 회귀 테스트를 가능하게 한다 — 판단(어떤 방을 재사용/신규 생성할지)만
// 담고, 실제 POST /api/spaces 는 호출부(setup.tsx)가 계획을 받아 수행한다.
//
// POST /api/spaces 는 append-only(중복명 허용)이므로 재클릭·floorplan PUT 실패 후 재시도 시
// 무조건 재-POST 하면 공간이 중복 생성된다. 기존 목록을 이름별 큐로 만들어 각 방을 순서대로
// 소비(shift)하면, 재시도는 기존 공간을 재사용(skip)하고 **의도적 동명 방 여러 개는 각자 별도
// 공간에 1:1 매칭**돼 병합되지 않는다.

export interface ExistingSpace {
  id: string;
  name: string;
}

export interface ReconcileRoom {
  id: string;
  name?: string;
  default_name?: string;
}

export interface SpacePlanItem {
  /** 위저드 방 id (spaceIdMap 키). */
  roomId: string;
  /** 공간 이름(신규 생성 시 POST 바디). */
  name: string;
  /** 재사용할 기존 공간 id — 있으면 POST skip, null 이면 신규 생성. */
  reuseId: string | null;
}

export function planSpaceReconcile(
  existing: ExistingSpace[],
  rooms: ReconcileRoom[],
): SpacePlanItem[] {
  const idsByName = new Map<string, string[]>();
  for (const s of existing ?? []) {
    const ids = idsByName.get(s.name);
    if (ids) ids.push(s.id);
    else idsByName.set(s.name, [s.id]);
  }
  return rooms.map((room) => {
    const name = room.name || room.default_name || room.id;
    const reuseId = idsByName.get(name)?.shift() ?? null;
    return { roomId: room.id, name, reuseId };
  });
}
