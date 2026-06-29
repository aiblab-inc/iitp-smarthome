import type { Device, DeviceStateMap } from '@omnihub/ui';

interface Props {
  device: Device;
  states: DeviceStateMap;
  onToggle: (device: Device, on: boolean) => void;
}

export function DeviceCard({ device, states, onToggle }: Props) {
  // Legacy Matter UI expects device.node_id and device.endpoint_id
  const deviceNodeId = (device as any).node_id || device.id;
  const deviceEndpointId = (device as any).endpoint_id || 1;
  const deviceLabel = (device as any).label || device.name;
  
  const onOffKey  = `${deviceNodeId}:${deviceEndpointId}:onOff`;
  const levelKey  = `${deviceNodeId}:${deviceEndpointId}:currentLevel`;
  const rawVal    = states[onOffKey];
  const isOn      = Boolean(rawVal);
  const level     = typeof states[levelKey] === 'number' ? states[levelKey] as number : null;
  const hasState  = onOffKey in states;

  return (
    <div className={`device-card${isOn ? ' active' : ''}${!hasState ? ' unknown' : ''}`}>
      <div className="device-label">{deviceLabel}</div>
      <div className="device-node">{deviceNodeId} · ep{deviceEndpointId}</div>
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
