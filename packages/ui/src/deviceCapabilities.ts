// 기기 능력 검출 + 제어 intent 인코딩 (frontend.md §11-6 "복합 기기 제어 표면").
//
// 카드는 개요(on/off)만 맡고, 능력이 여러 개인 기기의 조작은 상세에서 한다. 어떤 기기가 상세를
// 갖는지는 **능력 = 클러스터 속성의 실재**로 파생한다 — `device_type` 하드코딩 목록이 아니다
// (카드가 `has(6,'onOff')` 로 controllable 을 파생하는 방식과 동형). 검출 소스인 attr 상태는
// 커미셔닝 직후 백필로 채워진다(D30 M6).
//
// intent 는 invoke 인자와 **낙관 투영**을 함께 싣는다. "어느 명령이 어느 속성을 바꾸는가"는
// 능력 지식이라 공유 패키지 소속이고, 앱은 store.optimistic + sendControl 배선만 한다(R1).
//
// ⚠️ 명령명·인자는 matter.js ClusterClient 시그니처가 정본이며 **전건 라이브 실측**(2026-08-21,
// home-seed 기기 대상)했다. 특히:
//   - moveToLevel·moveToColorTemperature 는 transitionTime·optionsMask·optionsOverride 가
//     **필수**다. 누락 시 `ValidationMandatoryFieldMissingError` (실측).
//   - DoorLock 은 `lockDoor`/`unlockDoor` 다. `lock`/`unlock` 은 matter.js 에 없는 메서드로
//     `Command 'unlock' not found on cluster 257` 을 받는다(실측).
import type { DeviceStateMap } from './types';
import type { DeviceCardModel } from './DeviceCardView';

export const CL = {
  onOff: 6, level: 8, valve: 129, doorLock: 257, windowCovering: 258, thermostat: 513, colorControl: 768,
} as const;

/** moveTo* 계열의 필수 전이 인자. 0 = 즉시 · 옵션 비트 미설정. */
const XFER = { transitionTime: 0, optionsMask: 0, optionsOverride: 0 } as const;

export type CapabilityId = 'level' | 'colorTemp' | 'thermostat' | 'lift' | 'lock' | 'valve';

/** 낙관 반영 대상. value 단위는 **서버 확정값과 동일**해야 롤백·확정이 맞물린다. */
export interface OptimisticProjection {
  cl: number;
  attribute: string;
  value: number;
}

export interface ControlIntent {
  cl: number;
  command: string;
  value: Record<string, number>;
  /** 비어 있을 수 있다(현재값 미상인 상대 명령) — 그 경우 전송만 하고 낙관 반영은 생략. */
  optimistic: OptimisticProjection[];
}

// 능력 → 그 능력이 존재함을 증명하는 대표 속성.
const PROBE: Record<CapabilityId, { cl: number; attrs: string[] }> = {
  level:      { cl: CL.level,          attrs: ['currentLevel'] },
  colorTemp:  { cl: CL.colorControl,   attrs: ['colorTemperatureMireds'] },
  thermostat: { cl: CL.thermostat,     attrs: ['occupiedCoolingSetpoint', 'occupiedHeatingSetpoint'] },
  lift:       { cl: CL.windowCovering, attrs: ['currentPositionLiftPercent100ths'] },
  lock:       { cl: CL.doorLock,       attrs: ['lockState'] },
  valve:      { cl: CL.valve,          attrs: ['currentState'] },
};

const ORDER: CapabilityId[] = ['level', 'colorTemp', 'thermostat', 'lift', 'lock', 'valve'];

export function deviceCapabilities(device: DeviceCardModel, states: DeviceStateMap): CapabilityId[] {
  const { node_id: n, endpoint_id: ep } = device;
  return ORDER.filter((id) => {
    const p = PROBE[id];
    return p.attrs.some((a) => `${n}:${ep}:${p.cl}:${a}` in states);
  });
}

/** 상세를 열 기기인가. cl 6 **뿐인** 기기(주방등·현관등)는 카드 인라인 토글로 끝난다. */
export function hasDetail(device: DeviceCardModel, states: DeviceStateMap): boolean {
  return deviceCapabilities(device, states).length > 0;
}

/**
 * 기기가 **켜져 있어야** 먹히는 능력.
 *
 * LevelControl·ColorControl 의 moveTo* 는 `optionsMask`/`optionsOverride` 가 0(=오버라이드
 * 안 함)이면 Matter 의 `executeIfOff` 기본값에 따라 **꺼진 기기에서 무시된다.** 서버는 `ok:true`
 * 를 돌려주는데 속성은 그대로다 — 조용한 무동작이라, 조작 자체를 막아 사용자가 죽은 컨트롤을
 * 만지지 않게 한다. (실측 2026-08-21, 거실등: off 상태 moveToLevel·moveToColorTemperature 둘 다
 * ok:true·무변화 → on 전환 후 동일 명령은 반영.)
 *
 * executeIfOff 를 강제로 켜서 "밝기를 만지면 켜진다"로 만드는 선택지도 있으나, 사용자가 지시하지
 * 않은 전원 조작을 끼워 넣게 되므로 택하지 않았다.
 */
export const REQUIRES_ON: ReadonlySet<CapabilityId> = new Set<CapabilityId>(['level', 'colorTemp']);

/** 전원이 꺼져 있는가. onOff 를 아예 안 가진 기기는 `false`(해당 없음). */
export function isPoweredOff(device: DeviceCardModel, states: DeviceStateMap): boolean {
  const k = `${device.node_id}:${device.endpoint_id}:${CL.onOff}:onOff`;
  return k in states && !states[k];
}

// ── intent 빌더 ────────────────────────────────────────────────────────────────

/** 밝기 0~254. */
export function setLevel(level: number): ControlIntent {
  const v = clamp(Math.round(level), 0, 254);
  return {
    cl: CL.level, command: 'moveToLevel', value: { level: v, ...XFER },
    optimistic: [{ cl: CL.level, attribute: 'currentLevel', value: v }],
  };
}

/** 색온도(mireds — 값이 클수록 따뜻하다). */
export function setColorTemp(mireds: number): ControlIntent {
  const v = Math.round(mireds);
  return {
    cl: CL.colorControl, command: 'moveToColorTemperature', value: { colorTemperatureMireds: v, ...XFER },
    optimistic: [{ cl: CL.colorControl, attribute: 'colorTemperatureMireds', value: v }],
  };
}

/** 블라인드 내림 정도 0~100%(100 = 완전히 닫힘). 와이어 단위는 100ths. */
export function setLiftPercent(percent: number): ControlIntent {
  const hundredths = clamp(Math.round(percent), 0, 100) * 100;
  return {
    cl: CL.windowCovering, command: 'goToLiftPercentage', value: { liftPercent100thsValue: hundredths },
    optimistic: [{ cl: CL.windowCovering, attribute: 'currentPositionLiftPercent100ths', value: hundredths }],
  };
}

/**
 * 목표온도 상대 증감(±°C). Thermostat 의 절대 setpoint 는 **속성쓰기**라 프론트 제어 경로
 * (InvokeCommand 전용)로 닿지 않는다 → 표준 명령인 setpointRaiseLower 로 스텝 조작한다.
 * mode 2 = Both(존재하는 setpoint 전부) · amount 단위 = 0.1°C.
 *
 * 상대 명령이라 낙관 투영은 **현재값을 알 때만** 만든다. `current` 는 centi-°C(서버 단위).
 */
export function stepSetpoint(
  deltaC: number,
  current: { cooling: number | null; heating: number | null },
): ControlIntent {
  const optimistic: OptimisticProjection[] = [];
  const deltaCenti = Math.round(deltaC * 100);
  if (current.cooling != null) {
    optimistic.push({ cl: CL.thermostat, attribute: 'occupiedCoolingSetpoint', value: current.cooling + deltaCenti });
  }
  if (current.heating != null) {
    optimistic.push({ cl: CL.thermostat, attribute: 'occupiedHeatingSetpoint', value: current.heating + deltaCenti });
  }
  return {
    cl: CL.thermostat, command: 'setpointRaiseLower',
    value: { mode: 2, amount: Math.round(deltaC * 10) },
    optimistic,
  };
}

/** 도어락. lockState enum: 1 = 잠김 · 2 = 해제. */
export function setLock(locked: boolean): ControlIntent {
  return {
    cl: CL.doorLock, command: locked ? 'lockDoor' : 'unlockDoor', value: {},
    optimistic: [{ cl: CL.doorLock, attribute: 'lockState', value: locked ? 1 : 2 }],
  };
}

/** 밸브. currentState enum: 0 = 닫힘 · 1 = 열림. */
export function setValve(open: boolean): ControlIntent {
  return {
    cl: CL.valve, command: open ? 'open' : 'close', value: {},
    optimistic: [{ cl: CL.valve, attribute: 'currentState', value: open ? 1 : 0 }],
  };
}

function clamp(v: number, lo: number, hi: number): number {
  return Math.min(hi, Math.max(lo, v));
}
