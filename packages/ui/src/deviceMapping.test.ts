import { describe, it, expect } from 'vitest';
import { unassignedToCard, buildDevicePins, type UnassignedItem, type Placement } from './deviceMapping';
import type { DeviceCardModel } from './DeviceCardView';
import type { DeviceStateMap } from './types';

const key = (nodeId: string, ep: number, cl: number, attribute: string) => `${nodeId}:${ep}:${cl}:${attribute}`;

describe('unassignedToCard', () => {
  it('OnOff(cl 6) 보유 엔드포인트를 우선 선택한다', () => {
    const u: UnassignedItem = {
      node_id: 'n1',
      metadata: {
        info: { product_name: '거실등' },
        endpoints: [
          { ep: 1, device_type: 10, clusters: [{ cl: 3 }] },
          { ep: 2, device_type: 256, clusters: [{ cl: 6 }] },
        ],
      },
    };
    const card = unassignedToCard(u);
    expect(card.endpoint_id).toBe(2); // cl6 보유 ep
    expect(card.device_type).toBe(256);
    expect(card.label).toBe('거실등');
    expect(card.space_id).toBe('');
  });

  it('OnOff 보유 ep 가 없으면 첫 ep 를 쓴다', () => {
    const u: UnassignedItem = {
      node_id: 'n2',
      metadata: { endpoints: [{ ep: 5, device_type: 770, clusters: [{ cl: 1026 }] }] },
    };
    const card = unassignedToCard(u);
    expect(card.endpoint_id).toBe(5);
  });

  it('product_name 이 없으면 라벨을 node_id 로 폴백한다', () => {
    const u: UnassignedItem = { node_id: 'node-xyz', metadata: { endpoints: [{ ep: 1, device_type: 0 }] } };
    const card = unassignedToCard(u);
    expect(card.label).toBe('node-xyz');
  });

  it('endpoints 가 전혀 없으면 ep=1·type=0 폴백', () => {
    const u: UnassignedItem = { node_id: 'n3' };
    const card = unassignedToCard(u);
    expect(card.endpoint_id).toBe(1);
    expect(card.device_type).toBe(0);
    expect(card.label).toBe('n3');
  });
});

describe('buildDevicePins', () => {
  const devices: DeviceCardModel[] = [
    { node_id: 'nA', endpoint_id: 1, label: 'A등', space_id: 'living', device_type: 256 },
    { node_id: 'nB', endpoint_id: 2, label: 'B등', space_id: '', device_type: 256 },
  ];

  it('placement⋈device⋈store 를 조인하고 byNode 에 없는 placement 는 skip 한다', () => {
    const placements: Placement[] = [
      { node_id: 'nA', x: 1, y: 2 },
      { node_id: 'ghost', x: 9, y: 9 }, // reg 에 없음 → skip
    ];
    const states: DeviceStateMap = { [key('nA', 1, 6, 'onOff')]: 1 };
    const pins = buildDevicePins(placements, devices, states, key);
    expect(pins).toHaveLength(1);
    expect(pins[0].node_id).toBe('nA');
    expect(pins[0].x).toBe(1);
    expect(pins[0].y).toBe(2);
    expect(pins[0].label).toBe('A등');
    expect(pins[0].on).toBe(true); // onOff=1 → true
  });

  it('store onOff 값이 없으면 on=null 로 둔다', () => {
    const placements: Placement[] = [{ node_id: 'nA', x: 0, y: 0 }];
    const pins = buildDevicePins(placements, devices, {}, key);
    expect(pins[0].on).toBeNull();
  });

  // F7 회귀(핵심): flagUnassigned 옵션의 표시 불변 보증.
  // opts 생략 시 결과 핀에 `unassigned` 키 자체가 부재해야 한다(DevicePane 개요 표시 불변).
  it('F7: flagUnassigned 생략 시 핀에 unassigned 키가 존재하지 않는다(DevicePane 표시 불변)', () => {
    const placements: Placement[] = [
      { node_id: 'nA', x: 0, y: 0 }, // space_id 있음
      { node_id: 'nB', x: 1, y: 1 }, // space_id 빈값
    ];
    const pins = buildDevicePins(placements, devices, {}, key);
    for (const pin of pins) {
      expect('unassigned' in pin).toBe(false);
    }
  });

  it('F7: flagUnassigned=true 면 space_id 빈 기기에만 unassigned:true 를 부여한다(핀 배치 화면)', () => {
    const placements: Placement[] = [
      { node_id: 'nA', x: 0, y: 0 }, // space_id='living'
      { node_id: 'nB', x: 1, y: 1 }, // space_id=''
    ];
    const pins = buildDevicePins(placements, devices, {}, key, { flagUnassigned: true });
    const byNode = Object.fromEntries(pins.map((p) => [p.node_id, p]));
    expect('unassigned' in byNode.nA).toBe(true);
    expect(byNode.nA.unassigned).toBe(false); // 배정됨
    expect(byNode.nB.unassigned).toBe(true); // 미배정 → 앰버
  });
});
