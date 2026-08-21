import { describe, it, expect } from 'vitest';
import {
  deviceCapabilities, hasDetail, isPoweredOff, REQUIRES_ON,
  setLevel, setColorTemp, setLiftPercent, setLock, setValve, stepSetpoint,
} from './deviceCapabilities';
import type { DeviceCardModel } from './DeviceCardView';
import type { DeviceStateMap } from './types';

const dev = (n = 'node-1'): DeviceCardModel =>
  ({ node_id: n, endpoint_id: 1, label: '', space_id: 's', device_type: 0 });
const st = (pairs: Record<string, number | boolean>): DeviceStateMap => pairs as DeviceStateMap;

describe('능력 검출 — 상세를 여는 기준', () => {
  it('cl 6 뿐인 기기는 상세가 없다(주방등·현관등)', () => {
    const s = st({ 'node-1:1:6:onOff': false });
    expect(deviceCapabilities(dev(), s)).toEqual([]);
    expect(hasDetail(dev(), s)).toBe(false);
  });

  it('상태가 아예 비어도 안전하게 상세 없음', () => {
    expect(hasDetail(dev(), st({}))).toBe(false);
  });

  it('디밍·색온도 조명은 두 능력을 순서대로 노출', () => {
    const s = st({
      'node-1:1:6:onOff': true, 'node-1:1:8:currentLevel': 254,
      'node-1:1:768:colorTemperatureMireds': 250,
    });
    expect(deviceCapabilities(dev(), s)).toEqual(['level', 'colorTemp']);
  });

  it('난방 전용 온도조절기도 검출된다(cooling 부재)', () => {
    expect(deviceCapabilities(dev(), st({ 'node-1:1:513:occupiedHeatingSetpoint': 2200 })))
      .toEqual(['thermostat']);
  });

  it('블라인드·도어락·밸브 각각 검출', () => {
    expect(deviceCapabilities(dev(), st({ 'node-1:1:258:currentPositionLiftPercent100ths': 0 }))).toEqual(['lift']);
    expect(deviceCapabilities(dev(), st({ 'node-1:1:257:lockState': 1 }))).toEqual(['lock']);
    expect(deviceCapabilities(dev(), st({ 'node-1:1:129:currentState': 0 }))).toEqual(['valve']);
  });

  it('다른 노드·다른 ep 의 상태에 오염되지 않는다', () => {
    const s = st({ 'node-2:1:8:currentLevel': 254, 'node-1:2:8:currentLevel': 254 });
    expect(hasDetail(dev('node-1'), s)).toBe(false);
  });
});

describe('intent 인코딩 — matter.js 시그니처 정합(라이브 실측 기준)', () => {
  it('moveToLevel 은 필수 3인자를 반드시 포함한다(누락 시 서버가 거부)', () => {
    const i = setLevel(128);
    expect(i).toMatchObject({ cl: 8, command: 'moveToLevel' });
    expect(i.value).toEqual({ level: 128, transitionTime: 0, optionsMask: 0, optionsOverride: 0 });
  });

  it('moveToColorTemperature 도 필수 3인자를 포함한다', () => {
    const i = setColorTemp(300);
    expect(i.value).toEqual({
      colorTemperatureMireds: 300, transitionTime: 0, optionsMask: 0, optionsOverride: 0,
    });
  });

  it('밝기는 0~254 로 클램프된다', () => {
    expect(setLevel(999).value.level).toBe(254);
    expect(setLevel(-5).value.level).toBe(0);
  });

  it('도어락은 lockDoor/unlockDoor — lock/unlock 은 matter.js 에 없다', () => {
    expect(setLock(true).command).toBe('lockDoor');
    expect(setLock(false).command).toBe('unlockDoor');
  });

  it('블라인드 % 는 와이어에서 100ths 로 변환된다', () => {
    expect(setLiftPercent(50).value.liftPercent100thsValue).toBe(5000);
    expect(setLiftPercent(100).value.liftPercent100thsValue).toBe(10000);
  });

  it('밸브 open/close', () => {
    expect(setValve(true).command).toBe('open');
    expect(setValve(false).command).toBe('close');
  });
});

describe('낙관 투영 — 서버 확정값과 같은 단위여야 롤백이 맞물린다', () => {
  it('lift 투영은 % 가 아니라 100ths', () => {
    expect(setLiftPercent(50).optimistic).toEqual([
      { cl: 258, attribute: 'currentPositionLiftPercent100ths', value: 5000 },
    ]);
  });

  it('lockState enum(1=잠김, 2=해제) 으로 투영', () => {
    expect(setLock(true).optimistic[0].value).toBe(1);
    expect(setLock(false).optimistic[0].value).toBe(2);
  });

  it('setpointRaiseLower 는 상대 명령 — 현재값(centi-°C)에 delta 를 더해 투영', () => {
    const i = stepSetpoint(0.5, { cooling: 2600, heating: null });
    expect(i.value).toEqual({ mode: 2, amount: 5 });          // amount 단위 = 0.1°C
    expect(i.optimistic).toEqual([{ cl: 513, attribute: 'occupiedCoolingSetpoint', value: 2650 }]);
  });

  it('mode=Both 라 두 setpoint 가 다 있으면 둘 다 투영', () => {
    expect(stepSetpoint(-0.5, { cooling: 2600, heating: 2200 }).optimistic).toEqual([
      { cl: 513, attribute: 'occupiedCoolingSetpoint', value: 2550 },
      { cl: 513, attribute: 'occupiedHeatingSetpoint', value: 2150 },
    ]);
  });

  it('현재값을 모르면 낙관을 만들지 않고 전송만 한다', () => {
    const i = stepSetpoint(0.5, { cooling: null, heating: null });
    expect(i.optimistic).toEqual([]);
    expect(i.value).toEqual({ mode: 2, amount: 5 });
  });
});

describe('전원 게이팅 — 꺼진 기기의 밝기·색온도는 조용히 무시된다(실측)', () => {
  it('level·colorTemp 만 켜짐을 요구한다', () => {
    expect([...REQUIRES_ON].sort()).toEqual(['colorTemp', 'level']);
    for (const c of ['thermostat', 'lift', 'lock', 'valve'] as const) {
      expect(REQUIRES_ON.has(c)).toBe(false);
    }
  });

  it('onOff=false 면 꺼짐', () => {
    expect(isPoweredOff(dev(), st({ 'node-1:1:6:onOff': false }))).toBe(true);
    expect(isPoweredOff(dev(), st({ 'node-1:1:6:onOff': true }))).toBe(false);
  });

  it('onOff 를 아예 안 가진 기기는 "꺼짐"이 아니다(도어락·밸브 오잠금 방지)', () => {
    expect(isPoweredOff(dev(), st({ 'node-1:1:257:lockState': 1 }))).toBe(false);
  });
});
