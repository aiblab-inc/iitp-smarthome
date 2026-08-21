// frontend/wallpad/src/components/ControlCanvas.tsx
// 제어 풀 캔버스(§2-1) — 평면도가 1차 타깃(핀 직접제어·풀캔버스)이고, 미작성·미배치 세대는 그리드 폴백.
// 평면도 존재 시 기본=평면도 + [평면도|그리드] 토글. 핀 클릭=on/off 토글, 방 클릭=그 공간 그리드.
import { useMemo, useState } from 'react';
import {
  DeviceCardView, FloorplanView, deviceTypeToIcon, hasDetail, useDevicePending,
  type ControlIntent, type DeviceCardModel, type DeviceStateMap, type DeviceStore, type CartesianData, type FloorplanPin,
} from '@omnihub/ui';
import { DeviceDetailSheet } from './DeviceDetailSheet';

interface Placement { node_id: string; x: number; y: number; }

export function ControlCanvas({
  spaces, devices, states, store, floorplan, placements, onToggle, onControl,
}: {
  spaces: { id: string; name: string }[];
  devices: DeviceCardModel[];
  states: DeviceStateMap;
  store: DeviceStore;
  floorplan: CartesianData | null;
  placements: Placement[];
  onToggle: (d: DeviceCardModel, on: boolean) => void;
  onControl: (d: DeviceCardModel, intent: ControlIntent) => void;
}) {
  const [active, setActive] = useState<string | null>(null);
  const pending = useDevicePending(store);
  // 상세를 연 기기(복합 기기만). 카드는 개요, 조작은 열어서 — §11-6 2단 구조.
  const [detail, setDetail] = useState<DeviceCardModel | null>(null);
  // 평면도 1차(§2-1): 있으면 평면도 기본, 없으면 그리드.
  const [mode, setMode] = useState<'grid' | 'floorplan'>('floorplan');
  const current = active ?? spaces[0]?.id ?? null;
  const shown = devices.filter((d) => d.space_id === current);
  const showFloorplan = !!floorplan && mode === 'floorplan';

  // 핀 = placement(x/y) ⋈ 할당 기기(node_id→ep/label/type) + store 상태(on/off). device_state 변경 시 자동 재렌더.
  const pins = useMemo<FloorplanPin[]>(() => {
    if (!floorplan) return [];
    const byNode = new Map<string, DeviceCardModel>();
    for (const d of devices) if (!byNode.has(d.node_id)) byNode.set(d.node_id, d);
    const out: FloorplanPin[] = [];
    for (const p of placements) {
      const d = byNode.get(p.node_id);
      if (!d) continue; // 미할당·stale placement 는 건너뜀
      const raw = states[store.key(d.node_id, d.endpoint_id, 6, 'onOff')];
      out.push({
        key: `${d.node_id}:${d.endpoint_id}`, node_id: d.node_id, ep: d.endpoint_id,
        x: p.x, y: p.y, type: deviceTypeToIcon(d.device_type), label: d.label,
        on: raw == null ? null : Boolean(raw),
      });
    }
    return out;
  }, [floorplan, placements, devices, states, store]);

  const onPinClick = (pin: FloorplanPin) => {
    const d = devices.find((x) => x.node_id === pin.node_id && x.endpoint_id === pin.ep);
    if (!d) return;
    if (hasDetail(d, states)) setDetail(d);       // 복합기기 = 카드 오픈
    else onToggle(d, !(pin.on === true));          // 간단기기 = 토글
  };

  // 카드 탭 = 복합 기기면 상세 열기. 토글 버튼 탭은 제외(카드 내부 위젯이 우선).
  const onCardTap = (d: DeviceCardModel, e: React.MouseEvent) => {
    if ((e.target as HTMLElement).closest('.dev-toggle')) return;
    if (hasDetail(d, states)) setDetail(d);
  };
  const onRoomClick = (spaceId: string) => { setActive(spaceId); setMode('grid'); };

  return (
    <section className="wp-control">
      <div className="wp-canvas-head">
        {!showFloorplan && (
          <div className="wp-space-tabs">
            {spaces.map((s) => (
              <button key={s.id} className={`wp-space-tab${current === s.id ? ' active' : ''}`} onClick={() => setActive(s.id)}>
                {s.name}
              </button>
            ))}
          </div>
        )}
        {floorplan && (
          <div className="wp-view-toggle">
            <button className={mode === 'floorplan' ? 'active' : ''} onClick={() => setMode('floorplan')}>평면도</button>
            <button className={mode === 'grid' ? 'active' : ''} onClick={() => setMode('grid')}>그리드</button>
          </div>
        )}
      </div>

      {showFloorplan ? (
        <div className="wp-fp-surface">
          <FloorplanView
            data={floorplan}
            pins={pins}
            spaces={spaces}
            selectedSpaceId={current}
            onRoomClick={onRoomClick}
            onPinClick={onPinClick}
          />
        </div>
      ) : (
        <div className="wp-device-grid">
          {shown.length === 0 ? (
            <div className="wp-empty">이 공간에 등록된 기기가 없습니다</div>
          ) : (
            shown.map((d) => {
              const openable = hasDetail(d, states);
              return (
                <div
                  key={`${d.node_id}:${d.endpoint_id}`}
                  className={`wp-card-slot${openable ? ' openable' : ''}`}
                  role={openable ? 'button' : undefined}
                  onClick={(e) => onCardTap(d, e)}
                >
                  <DeviceCardView device={d} states={states} onToggle={onToggle} />
                </div>
              );
            })
          )}
        </div>
      )}
      {detail && (
        <DeviceDetailSheet
          device={detail}
          states={states}
          pending={pending}
          onControl={onControl}
          onClose={() => setDetail(null)}
        />
      )}
    </section>
  );
}
