// Matter device_type ID → 아이콘 canon 키/명칭 해석.
// 정본 = packages/device-canon/device-types.json (DESIGN.md D25 §25.4, agent(Python)·UI 공통 로드).
// FloorplanView 핀 type 해석·DeviceCard 가 공유. 미수록·icon 없음 = 'generic' 폴백(canon icon_policy).
import canonData from '../../device-canon/device-types.json';

export interface DeviceTypeCanon {
  en: string;
  ko: string;
  icon?: string;
}

// canon['types'][str(device_type)] — reg 의 device_type 은 정수이므로 문자열 변환 후 조회.
const TYPES = (canonData as unknown as { types: Record<string, DeviceTypeCanon> }).types;

/** device_type → 아이콘 canon 키. 미수록·icon 없음 → 'generic'(DeviceIcon 자체 폴백과 일치). */
export function deviceTypeToIcon(deviceType: number | string): string {
  return TYPES[String(deviceType)]?.icon ?? 'generic';
}

/** device_type → 한국어 명칭(미수록 시 en 폴백, 둘 다 없으면 ''). UI 라벨/툴팁용. */
export function deviceTypeToKo(deviceType: number | string): string {
  const e = TYPES[String(deviceType)];
  return e?.ko ?? e?.en ?? '';
}

/** device_type → 영어 명칭(미수록 시 ''). UI 라벨/툴팁용. */
export function deviceTypeToEn(deviceType: number | string): string {
  return TYPES[String(deviceType)]?.en ?? '';
}

/** device_type → 전체 canon 엔트리(en/ko/icon) 또는 undefined. */
export function deviceTypeCanon(deviceType: number | string): DeviceTypeCanon | undefined {
  return TYPES[String(deviceType)];
}
