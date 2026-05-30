import { useState } from 'react';
import { DeviceCard } from './DeviceCard';
import type { Space, Device, DeviceStateMap } from '../types';

interface Props {
  spaces: Space[];
  devices: Device[];
  states: DeviceStateMap;
  sendWS: (payload: object) => void;
}

export function HomeControl({ spaces, devices, states, sendWS }: Props) {
  const [activeSpace, setActiveSpace] = useState<string | null>(null);

  const currentSpace = activeSpace ?? spaces[0]?.id ?? null;
  const filtered = devices.filter(d => d.space_id === currentSpace);

  function handleToggle(device: Device, on: boolean) {
    sendWS({
      type: 'control',
      node_id: device.node_id,
      ep: device.endpoint_id,
      cl: 6,
      command: on ? 'on' : 'off',
      value: {},
    });
  }

  return (
    <section className="col col-control">
      <div className="col-header">Home Control</div>
      <div className="space-tabs">
        {spaces.map(s => (
          <button
            key={s.id}
            className={`space-tab${(activeSpace ?? spaces[0]?.id) === s.id ? ' active' : ''}`}
            onClick={() => setActiveSpace(s.id)}
          >
            {s.name}
          </button>
        ))}
      </div>
      <div className="device-grid">
        {filtered.length === 0 ? (
          <div className="empty-msg">이 공간에 등록된 기기가 없습니다</div>
        ) : (
          filtered.map(d => (
            <DeviceCard
              key={`${d.node_id}:${d.endpoint_id}`}
              device={d}
              states={states}
              onToggle={handleToggle}
            />
          ))
        )}
      </div>
    </section>
  );
}
