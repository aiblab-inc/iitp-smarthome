// 기기 매핑 공유 로직(§11-6 항목3 R1 — 로직 공유 / 인스턴스 앱 소유). 웹 DevicePane·Devices 가
// 미할당 카탈로그→카드, placement⋈reg⋈store→평면도 핀을 조립하던 near-duplicate 를 단일화한다.
import type { DeviceStateMap } from './types';
import type { FloorplanPin } from './FloorplanView';
import type { DeviceCardModel } from './DeviceCardView';
import { deviceTypeToIcon } from './deviceCanon';

// 미등록(커미셔닝됐으나 라벨 없는) 기기 카탈로그 항목(state:device:unassigned).
export interface UnassignedItem {
  node_id: string;
  metadata?: { info?: { product_name?: string }; endpoints?: { ep: number; device_type: number; clusters?: { cl: number }[] }[] };
}

// 기기 배치(시각 오버레이) — placement 라우트 산물(x/y). geometry·reg 와 별개.
export interface Placement {
  node_id: string;
  x: number;
  y: number;
}

// 미할당 카탈로그 → 카드 모델. 제어 가능 엔드포인트(OnOff cl6 보유)를 우선, 없으면 첫 ep.
export function unassignedToCard(u: UnassignedItem): DeviceCardModel {
  const eps = u.metadata?.endpoints ?? [];
  const ctrl = eps.find((e) => e.clusters?.some((c) => c.cl === 6)) ?? eps[0];
  return {
    node_id: u.node_id,
    endpoint_id: ctrl?.ep ?? 1,
    label: u.metadata?.info?.product_name || u.node_id,
    space_id: '',
    device_type: ctrl?.device_type ?? 0,
  };
}

// 평면도 핀 조립 = placement(x/y) ⋈ 할당 기기(node_id→ep/label/type) + store 상태(on/off).
// flagUnassigned=true 면 공간 미배정 기기에 unassigned 앰버 플래그를 부여(핀 배치 화면 전용).
export function buildDevicePins(
  placements: Placement[],
  devices: DeviceCardModel[],
  states: DeviceStateMap,
  key: (nodeId: string, ep: number, cl: number, attribute: string) => string,
  opts?: { flagUnassigned?: boolean },
): FloorplanPin[] {
  const byNode = new Map<string, DeviceCardModel>();
  for (const d of devices) if (!byNode.has(d.node_id)) byNode.set(d.node_id, d);
  const out: FloorplanPin[] = [];
  for (const p of placements) {
    const d = byNode.get(p.node_id);
    if (!d) continue; // 미할당·stale placement 는 건너뜀
    const raw = states[key(d.node_id, d.endpoint_id, 6, 'onOff')];
    out.push({
      key: `${d.node_id}:${d.endpoint_id}`,
      node_id: d.node_id,
      ep: d.endpoint_id,
      x: p.x,
      y: p.y,
      type: deviceTypeToIcon(d.device_type),
      label: d.label,
      on: raw == null ? null : Boolean(raw),
      ...(opts?.flagUnassigned ? { unassigned: !d.space_id } : {}),
    });
  }
  return out;
}
