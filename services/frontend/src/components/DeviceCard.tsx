import type { Device, DeviceStateMap } from '../types';

interface Props {
  device: Device;
  states: DeviceStateMap;
  onToggle: (device: Device, on: boolean) => void;
}

export function DeviceCard({ device, states, onToggle }: Props) {
  const onOffKey  = `${device.node_id}:${device.endpoint_id}:onOff`;
  const levelKey  = `${device.node_id}:${device.endpoint_id}:currentLevel`;
  const rawVal    = states[onOffKey];
  const isOn      = Boolean(rawVal);
  const level     = typeof states[levelKey] === 'number' ? states[levelKey] as number : null;
  const hasState  = onOffKey in states;

  return (
    <div className={`device-card${isOn ? ' active' : ''}${!hasState ? ' unknown' : ''}`}>
      <div className="device-label">{device.label}</div>
      <div className="device-node">{device.node_id} · ep{device.endpoint_id}</div>
      {level !== null && (
        <div className="device-level">
          <div className="level-bar" style={{ width: `${Math.round((level / 254) * 100)}%` }} />
        </div>
      )}
      <button
        className={`toggle-btn${isOn ? ' on' : ''}`}
        onClick={() => onToggle(device, !isOn)}
        title={isOn ? '끄기' : '켜기'}
      >
        {!hasState ? '?' : isOn ? '켜짐' : '꺼짐'}
      </button>
    </div>
  );
}
