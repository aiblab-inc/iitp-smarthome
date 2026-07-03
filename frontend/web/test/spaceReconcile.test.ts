import { describe, it, expect } from 'vitest';
import { planSpaceReconcile } from '../src/spaceReconcile';

describe('planSpaceReconcile (F5 — setup step4 공간 멱등)', () => {
  it('빈 서버 목록: 모든 방을 신규 생성 계획(reuseId=null, 이름 파생)', () => {
    const plan = planSpaceReconcile([], [
      { id: 'r1', name: '거실' },
      { id: 'r2', name: '주방' },
    ]);
    expect(plan).toEqual([
      { roomId: 'r1', name: '거실', reuseId: null },
      { roomId: 'r2', name: '주방', reuseId: null },
    ]);
  });

  it('F5 회귀 — 재시도(기존 공간 존재): 같은 이름 방은 기존 id 재사용(POST skip)', () => {
    // floorplan PUT 실패 후 재클릭 시나리오: 1차에서 생긴 공간을 서버가 이미 보유.
    const existing = [
      { id: 'space-a', name: '거실' },
      { id: 'space-b', name: '주방' },
    ];
    const plan = planSpaceReconcile(existing, [
      { id: 'r1', name: '거실' },
      { id: 'r2', name: '주방' },
    ]);
    expect(plan).toEqual([
      { roomId: 'r1', name: '거실', reuseId: 'space-a' },
      { roomId: 'r2', name: '주방', reuseId: 'space-b' },
    ]);
    // 재사용 계획이므로 호출부는 POST 를 한 번도 하지 않는다 → 중복 생성 0.
    expect(plan.every((p) => p.reuseId !== null)).toBe(true);
  });

  it('F5 회귀 — 동명 방 2개는 병합되지 않고 각자 별도 공간에 1:1 매칭(멀티맵 shift)', () => {
    // 의도적으로 이름이 같은 방 둘("침실"). append-only 계약상 각자 별개 공간이어야 함.
    const existing = [
      { id: 'space-1', name: '침실' },
      { id: 'space-2', name: '침실' },
    ];
    const plan = planSpaceReconcile(existing, [
      { id: 'rA', name: '침실' },
      { id: 'rB', name: '침실' },
    ]);
    // 두 방이 서로 다른 기존 공간으로 매핑돼야 한다(하나로 붕괴 금지).
    expect(plan[0].reuseId).toBe('space-1');
    expect(plan[1].reuseId).toBe('space-2');
    expect(plan[0].reuseId).not.toBe(plan[1].reuseId);
  });

  it('동명 방이 기존 공간보다 많으면: 초과분은 신규 생성(reuseId=null)', () => {
    const existing = [{ id: 'space-1', name: '침실' }];
    const plan = planSpaceReconcile(existing, [
      { id: 'rA', name: '침실' },
      { id: 'rB', name: '침실' },
    ]);
    expect(plan[0].reuseId).toBe('space-1'); // 첫째는 재사용
    expect(plan[1].reuseId).toBe(null);      // 둘째는 신규
  });

  it('이름 파생: name > default_name > id 순 폴백', () => {
    const plan = planSpaceReconcile([], [
      { id: 'r1', name: '거실' },
      { id: 'r2', default_name: '주방' },
      { id: 'r3' },
    ]);
    expect(plan.map((p) => p.name)).toEqual(['거실', '주방', 'r3']);
  });

  it('부분 재사용: 기존에 없는 이름만 신규, 있는 이름은 재사용', () => {
    const existing = [{ id: 'space-a', name: '거실' }];
    const plan = planSpaceReconcile(existing, [
      { id: 'r1', name: '거실' },  // 재사용
      { id: 'r2', name: '서재' },  // 신규
    ]);
    expect(plan[0].reuseId).toBe('space-a');
    expect(plan[1].reuseId).toBe(null);
    expect(plan[1].name).toBe('서재');
  });
});
