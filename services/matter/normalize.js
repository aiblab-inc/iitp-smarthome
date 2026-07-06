// M3 — 비스칼라 attribute 값 정규화 (DESIGN D30 M3).
//
// matter.js 는 bitmap/struct attribute 를 object 로 디코드해 넘긴다(예: OccupancySensing
// occupancy → {occupied: true}). publishAttributeChange 가 이를 String(value) 로 직렬화하면
// "[object Object]" 가 HSET·발행돼 agent 프롬프트·자동화 조건 평가에 무의미 값이 유입된다.
//
// 정책(A안): ① 알려진 속성은 소비자 관점 의미 스칼라로 정규화(테이블) ② 미지 object/array 는
// JSON.stringify(bigint-safe) 폴백으로 정보 보존 ③ 스칼라는 그대로 통과.
// 적용 지점 = publishAttributeChange 진입점(백필도 동일 함수 경유) + activeReadNode.

const OCCUPANCY_SENSING_CL = 0x406; // 1030

// 알려진 struct/bitmap 속성 → 의미 스칼라 추출기. 필요 시 항목 추가.
const KNOWN_STRUCT_ATTRS = {
  [`${OCCUPANCY_SENSING_CL}:occupancy`]: (v) => Boolean(v?.occupied),
};

function bigintSafe(_k, v) {
  return typeof v === 'bigint' ? v.toString() : v;
}

/**
 * attribute 값 정규화 — 스칼라 통과, 알려진 struct 는 의미 스칼라, 미지 object 는 JSON 문자열.
 * @param {number} cl - cluster id
 * @param {string} attribute - attribute 이름 (camelCase)
 * @param {*} value - matter.js 디코드 값
 * @returns {boolean|number|string|null|undefined}
 */
export function normalizeAttrValue(cl, attribute, value) {
  if (value === null || value === undefined) return value;
  if (typeof value === 'bigint') return value.toString();
  if (typeof value !== 'object') return value; // boolean | number | string 통과

  const known = KNOWN_STRUCT_ATTRS[`${cl}:${attribute}`];
  if (known) return known(value);

  try {
    return JSON.stringify(value, bigintSafe);
  } catch {
    return String(value);
  }
}
