// 복합 기기 상세 본문 (frontend.md §11-6) — dumb/controlled: state in / intent out.
//
// **표면 셸(모달·드로어·시트)은 이 컴포넌트가 소유하지 않는다.** 소비자 3곳의 폭·맥락이 달라
// (웹 홈 그리드 ~42% pane · 웹 chat 인라인 카드 · 월패드 풀캔버스) 셸은 각 앱이 씌운다(R1).
//
// 슬라이더는 **커밋 시점에만 발사**한다 — onChange 마다 보내면 드래그 한 번에 InvokeCommand 가
// 수십 발 나간다. 드래그 중엔 로컬 상태로만 따라가고, 놓을 때(pointerup/keyup) 1회 전송한다.
// 전송 후 §8 PENDING 동안은 조작을 잠근다.
import { useEffect, useRef, useState } from 'react';
import type { DeviceStateMap } from './types';
import type { DeviceCardModel } from './DeviceCardView';
import {
  CL, REQUIRES_ON, type CapabilityId, type ControlIntent, deviceCapabilities, isPoweredOff,
  setColorTemp, setLevel, setLiftPercent, setLock, setValve, stepSetpoint,
} from './deviceCapabilities';

const SYSTEM_MODE: Record<number, string> = { 0: '꺼짐', 1: '자동', 3: '냉방', 4: '난방', 5: '예비난방', 7: '송풍' };
const SETPOINT_STEP_C = 0.5;
/** 색온도 물리 범위 폴백 — 기기가 physical min/max 를 안 알려줄 때만 쓴다. */
const MIRED_FALLBACK = { min: 153, max: 500 };

export function DeviceDetailView({
  device, states, pending, onControl,
}: {
  device: DeviceCardModel;
  states: DeviceStateMap;
  /** 서버 확정 대기 중인 스토어 키 집합(§8) — 해당 컨트롤을 잠근다. */
  pending: ReadonlySet<string>;
  onControl: (device: DeviceCardModel, intent: ControlIntent) => void;
}) {
  const n = device.node_id;
  const ep = device.endpoint_id;
  const key = (cl: number, attr: string) => `${n}:${ep}:${cl}:${attr}`;
  const num = (cl: number, attr: string): number | null => {
    const v = states[key(cl, attr)];
    return typeof v === 'number' ? v : null;
  };
  const locked = (cl: number, ...attrs: string[]) => attrs.some((a) => pending.has(key(cl, a)));

  const caps = deviceCapabilities(device, states);
  const off = isPoweredOff(device, states);
  const fire = (intent: ControlIntent) => onControl(device, intent);

  return (
    <div className="dev-detail">
      {caps.map((cap) => {
        // 꺼진 기기의 밝기·색온도는 조작해도 서버가 조용히 무시한다 → 아예 잠그고 이유를 밝힌다.
        const dead = off && REQUIRES_ON.has(cap);
        return (
          <section className="dev-detail-cap" key={cap}>
            {renderCap(cap, dead)}
            {dead && <div className="dev-detail-hint">켠 뒤에 조절할 수 있습니다</div>}
          </section>
        );
      })}
    </div>
  );

  function renderCap(cap: CapabilityId, dead: boolean) {
    switch (cap) {
      case 'level': {
        const cur = num(CL.level, 'currentLevel') ?? 0;
        return (
          <SliderRow
            label="밝기"
            value={Math.round((cur / 254) * 100)}
            min={0} max={100} step={1} unit="%"
            disabled={dead || locked(CL.level, 'currentLevel')}
            onCommit={(pct) => fire(setLevel(Math.round((pct / 100) * 254)))}
          />
        );
      }
      case 'colorTemp': {
        const cur = num(CL.colorControl, 'colorTemperatureMireds') ?? MIRED_FALLBACK.min;
        const min = num(CL.colorControl, 'colorTempPhysicalMinMireds') ?? MIRED_FALLBACK.min;
        const max = num(CL.colorControl, 'colorTempPhysicalMaxMireds') ?? MIRED_FALLBACK.max;
        return (
          <SliderRow
            label="색온도"
            value={cur} min={min} max={max} step={1} unit="K"
            // mired → 켈빈 표시(사용자에겐 K 가 익숙하다). 슬라이더 값 자체는 mired 라
            // 오른쪽으로 갈수록 따뜻해진다 — 표시 숫자는 반대로 줄어든다.
            format={(m) => `${Math.round(1e6 / Math.max(1, m))}`}
            disabled={dead || locked(CL.colorControl, 'colorTemperatureMireds')}
            onCommit={(mireds) => fire(setColorTemp(mireds))}
          />
        );
      }
      case 'thermostat': {
        const cooling = num(CL.thermostat, 'occupiedCoolingSetpoint');
        const heating = num(CL.thermostat, 'occupiedHeatingSetpoint');
        const setp = cooling ?? heating;
        const localT = num(CL.thermostat, 'localTemperature');
        const mode = num(CL.thermostat, 'systemMode');
        const busy = locked(CL.thermostat, 'occupiedCoolingSetpoint', 'occupiedHeatingSetpoint');
        return (
          <>
            <div className="dev-detail-head">
              <span className="dev-detail-label">목표온도</span>
              <span className="dev-detail-val">{setp != null ? `${(setp / 100).toFixed(1)}°C` : '—'}</span>
            </div>
            <div className="dev-detail-stepper">
              <button type="button" disabled={busy}
                onClick={() => fire(stepSetpoint(-SETPOINT_STEP_C, { cooling, heating }))}>−</button>
              <button type="button" disabled={busy}
                onClick={() => fire(stepSetpoint(+SETPOINT_STEP_C, { cooling, heating }))}>+</button>
            </div>
            <div className="dev-detail-meta">
              {localT != null && <span>현재 {(localT / 100).toFixed(1)}°C</span>}
              {mode != null && <span>모드 {SYSTEM_MODE[mode] ?? mode}</span>}
            </div>
            {/* 모드 전환·절대 설정온도는 Matter 속성쓰기라 프론트 제어 경로(InvokeCommand
                전용)로 닿지 않는다 — 표시만 한다. 정본 = frontend.md §11-6. */}
          </>
        );
      }
      case 'lift': {
        const cur = num(CL.windowCovering, 'currentPositionLiftPercent100ths') ?? 0;
        return (
          <SliderRow
            label="내림"
            value={Math.round(cur / 100)}
            min={0} max={100} step={1} unit="%"
            disabled={locked(CL.windowCovering, 'currentPositionLiftPercent100ths')}
            onCommit={(pct) => fire(setLiftPercent(pct))}
          />
        );
      }
      case 'lock': {
        const st = num(CL.doorLock, 'lockState');
        const busy = locked(CL.doorLock, 'lockState');
        return (
          <ChoiceRow
            label="잠금"
            options={[{ text: '잠금', on: st === 1, act: () => fire(setLock(true)) },
                      { text: '해제', on: st === 2, act: () => fire(setLock(false)) }]}
            disabled={busy}
          />
        );
      }
      case 'valve': {
        const st = num(CL.valve, 'currentState');
        const busy = locked(CL.valve, 'currentState');
        return (
          <ChoiceRow
            label="밸브"
            options={[{ text: '열기', on: st === 1, act: () => fire(setValve(true)) },
                      { text: '닫기', on: st === 0, act: () => fire(setValve(false)) }]}
            disabled={busy}
          />
        );
      }
    }
  }
}

/** 드래그 중엔 로컬, 놓을 때 1회 발사. 서버 확정값이 바뀌면 로컬을 그 값으로 재동기한다. */
function SliderRow({
  label, value, min, max, step, unit, disabled, format, onCommit,
}: {
  label: string; value: number; min: number; max: number; step: number; unit: string;
  disabled: boolean; format?: (v: number) => string; onCommit: (v: number) => void;
}) {
  const [draft, setDraft] = useState(value);
  const [dragging, setDragging] = useState(false);
  // 드래그 중이 아닐 때만 서버값을 따른다 — 조작 중 값이 손에서 튀는 것을 막는다.
  useEffect(() => { if (!dragging) setDraft(value); }, [value, dragging]);

  // commit 은 **ref 로 최신값을 읽는다.** state 클로저로 읽으면 마지막 onChange 와 pointerup 이
  // 같은 tick 에 들어올 때(빠른 플릭·프로그램 조작) 리렌더 전 옛 draft 를 보고 전송을 건너뛴다.
  const draftRef = useRef(draft);
  const valueRef = useRef(value);
  draftRef.current = draft;
  valueRef.current = value;

  const setDrag = (v: number) => { draftRef.current = v; setDragging(true); setDraft(v); };
  const commit = () => {
    setDragging(false);
    if (draftRef.current !== valueRef.current) onCommit(draftRef.current);
  };

  return (
    <div className="dev-detail-row">
      <div className="dev-detail-head">
        <span className="dev-detail-label">{label}</span>
        <span className="dev-detail-val">{(format ? format(draft) : String(draft)) + unit}</span>
      </div>
      <input
        type="range" min={min} max={max} step={step} value={draft} disabled={disabled}
        aria-label={label}
        onChange={(e) => setDrag(Number(e.target.value))}
        onPointerUp={commit}
        onKeyUp={commit}
        onBlur={() => { if (dragging) commit(); }}
      />
    </div>
  );
}

function ChoiceRow({
  label, options, disabled,
}: {
  label: string;
  options: { text: string; on: boolean; act: () => void }[];
  disabled: boolean;
}) {
  return (
    <div className="dev-detail-row">
      <div className="dev-detail-head">
        <span className="dev-detail-label">{label}</span>
      </div>
      <div className="dev-detail-choice">
        {options.map((o) => (
          <button key={o.text} type="button" className={o.on ? 'on' : ''} disabled={disabled} onClick={o.act}>
            {o.text}
          </button>
        ))}
      </div>
    </div>
  );
}
