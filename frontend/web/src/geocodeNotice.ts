// `PUT /api/household` 응답의 `geocode` 필드 → 사용자 안내 문구(정본 = svc-gateway §279).
//
// 주소 저장은 파생 성공 여부와 **독립**이다(어느 경우든 200). 따라서 이 문구는 흐름을 막지
// 않는 안내로만 쓴다 — 파생 실패를 조용히 넘기면 세대가 lat/lon 없이 "설정 완료"로 판정되고
// 날씨·주변 장소 검색이 한참 뒤 원인불명으로 깨진다(2026-08-18 실사고).
//
// 필드는 **주소를 제출한 요청에만** 실린다. 값이 없거나 `ok` 면 안내 없음(null).
export type GeocodeResult = 'ok' | 'skipped_no_key' | 'failed';

export function geocodeNotice(result?: string | null): string | null {
  if (!result || result === 'ok') return null;

  // 미지의 값도 "파생 안 됨"으로 취급한다 — 서버가 사유를 추가해도 안내가 사라지지 않도록.
  const why =
    result === 'skipped_no_key' ? '지도 API 키가 설정되어 있지 않습니다'
    : result === 'failed' ? '주소를 찾지 못했거나 지도 서비스 호출이 실패했습니다'
    : '알 수 없는 사유로 좌표 파생이 생략되었습니다';

  return `주소는 저장되었지만 좌표(위도·경도)를 파생하지 못했습니다 — ${why}. 날씨·주변 장소 검색 기능이 제한될 수 있습니다.`;
}
