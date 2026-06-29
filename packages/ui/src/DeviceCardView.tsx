// 공유 기기 카드(§5·§8) — controlled: state in / intent out. 표시명 = label → canon ko → en → node_id.
import type { DeviceStateMap } from './types';
import { deviceTypeToKo, deviceTypeToEn } from './deviceCanon';

export interface DeviceCardModel {
  node_id: string; endpoint_id: number; label: string; space_id: string; device_type: number;
}

export function deviceDisplayName(d: DeviceCardModel): string {
  return d.label || deviceTypeToKo(d.device_type) || deviceTypeToEn(d.device_type) || d.node_id;
}

const AIR_QUALITY = ['알수없음', '좋음', '보통', '약간나쁨', '나쁨', '매우나쁨', '위험'];
const SYSTEM_MODE: Record<number, string> = { 0: '꺼짐', 1: '자동', 3: '냉방', 4: '난방', 5: '예비난방', 7: '송풍' };
const OP_STATE: Record<number, string> = { 0: '정지', 1: '동작중', 2: '일시정지', 3: '오류' };
const VALVE_STATE: Record<number, string> = { 0: '닫힘', 1: '열림', 2: '전환중' };

export function DeviceCardView({
  device, states, onToggle,
}: {
  device: DeviceCardModel;
  states: DeviceStateMap;
  onToggle: (d: DeviceCardModel, on: boolean) => void;
}) {
  const n = device.node_id;
  const ep = device.endpoint_id;
  const g = (cl: number, attr: string) => states[`${n}:${ep}:${cl}:${attr}`];
  const has = (cl: number, attr: string) => `${n}:${ep}:${cl}:${attr}` in states;
  const num = (v: unknown): number | null => (typeof v === 'number' ? v : null);

  const controllable = has(6, 'onOff');
  const isOn = Boolean(g(6, 'onOff'));
  const level = num(g(8, 'currentLevel'));
  const brightnessPct = level != null ? Math.round((level / 254) * 100) : null;

  const readouts: { label: string; value: string }[] = [];
  const t = num(g(1026, 'measuredValue'));
  if (t != null) readouts.push({ label: '온도', value: `${(t / 100).toFixed(1)}°C` });
  const h = num(g(1029, 'measuredValue'));
  if (h != null) readouts.push({ label: '습도', value: `${Math.round(h / 100)}%` });
  const lt = num(g(513, 'localTemperature'));
  if (lt != null) readouts.push({ label: '현재', value: `${(lt / 100).toFixed(1)}°C` });
  const mode = num(g(513, 'systemMode'));
  if (mode != null) readouts.push({ label: '모드', value: SYSTEM_MODE[mode] ?? String(mode) });
  const setC = num(g(513, 'occupiedCoolingSetpoint'));
  const setH = num(g(513, 'occupiedHeatingSetpoint'));
  const setp = setC ?? setH;
  if (setp != null) readouts.push({ label: '설정', value: `${(setp / 100).toFixed(1)}°C` });
  const lock = g(257, 'lockState');
  if (lock != null) readouts.push({ label: '잠금', value: lock === 1 ? '잠김' : lock === 2 ? '해제' : '미잠금' });
  const pos = num(g(258, 'currentPositionLiftPercent100ths'));
  if (pos != null) readouts.push({ label: '내림', value: `${Math.round(pos / 100)}%` });
  const occ = g(1030, 'occupancy');
  if (occ != null) readouts.push({ label: '재실', value: Number(occ) & 1 ? '있음' : '없음' });
  const contact = g(69, 'stateValue');
  if (contact != null) readouts.push({ label: '접점', value: contact ? '감지' : '해제' });
  const aq = num(g(91, 'airQuality'));
  if (aq != null) readouts.push({ label: '공기질', value: AIR_QUALITY[aq] ?? String(aq) });
  const valve = num(g(129, 'currentState'));
  if (valve != null) readouts.push({ label: '밸브', value: VALVE_STATE[valve] ?? String(valve) });
  const op = num(g(96, 'operationalState'));
  if (op != null) readouts.push({ label: '동작', value: OP_STATE[op] ?? String(op) });
  const power = num(g(144, 'activePower'));
  if (power != null && controllable) readouts.push({ label: '전력', value: `${Math.round(power / 1000)}W` });

  const known = controllable || readouts.length > 0;
  const name = deviceDisplayName(device);

  return (
    <div className={`dev-card${controllable && isOn ? ' on' : ''}${!known ? ' unknown' : ''}`} title={`${n} · ep${ep}`}>
      <div className="dev-card-top">
        <span className="dev-label">{name}</span>
        {controllable ? (
          <button className={`dev-toggle${isOn ? ' on' : ''}`} onClick={() => onToggle(device, !isOn)} title={isOn ? '끄기' : '켜기'}>
            {isOn ? '켜짐' : '꺼짐'}
          </button>
        ) : (
          <span className="dev-tag">센서</span>
        )}
      </div>
      {controllable && brightnessPct != null && (
        <div className="dev-readout">
          <span className="dev-readout-label">밝기</span>
          <div className="dev-level"><div className="dev-level-bar" style={{ width: `${brightnessPct}%` }} /></div>
          <span className="dev-readout-val">{brightnessPct}%</span>
        </div>
      )}
      {readouts.map((r) => (
        <div className="dev-readout" key={r.label}>
          <span className="dev-readout-label">{r.label}</span>
          <span className="dev-readout-val">{r.value}</span>
        </div>
      ))}
      {!known && <div className="dev-meta">상태 정보 없음</div>}
    </div>
  );
}
