// frontend/wallpad/src/components/ControlCanvas.tsx
// 제어 풀 캔버스(§2-1) — 공간 탭 + 기기 카드 그리드. MVP=그리드(평면도 풀캔버스는 post-MVP §13).
import { useState } from 'react';
import { DeviceCardView, type DeviceCardModel, type DeviceStateMap } from '@omnihub/ui';

export function ControlCanvas({
  spaces, devices, states, onToggle,
}: {
  spaces: { id: string; name: string }[];
  devices: DeviceCardModel[];
  states: DeviceStateMap;
  onToggle: (d: DeviceCardModel, on: boolean) => void;
}) {
  const [active, setActive] = useState<string | null>(null);
  const current = active ?? spaces[0]?.id ?? null;
  const shown = devices.filter((d) => d.space_id === current);

  return (
    <section className="wp-control">
      <div className="wp-space-tabs">
        {spaces.map((s) => (
          <button key={s.id} className={`wp-space-tab${current === s.id ? ' active' : ''}`} onClick={() => setActive(s.id)}>
            {s.name}
          </button>
        ))}
      </div>
      <div className="wp-device-grid">
        {shown.length === 0 ? (
          <div className="wp-empty">이 공간에 등록된 기기가 없습니다</div>
        ) : (
          shown.map((d) => (
            <DeviceCardView key={`${d.node_id}:${d.endpoint_id}`} device={d} states={states} onToggle={onToggle} />
          ))
        )}
      </div>
    </section>
  );
}
