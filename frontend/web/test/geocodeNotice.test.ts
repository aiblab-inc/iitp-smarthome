import { describe, it, expect } from 'vitest';
import { geocodeNotice } from '../src/geocodeNotice';

describe('geocodeNotice (세대 주소 좌표 파생 결과 안내)', () => {
  it('ok·부재·빈값은 안내 없음', () => {
    expect(geocodeNotice('ok')).toBeNull();
    expect(geocodeNotice(undefined)).toBeNull();
    expect(geocodeNotice(null)).toBeNull();
    expect(geocodeNotice('')).toBeNull();
  });

  it('skipped_no_key: 키 미설정을 사유로 안내', () => {
    const msg = geocodeNotice('skipped_no_key');
    expect(msg).toContain('지도 API 키');
    expect(msg).toContain('저장되었지만');
  });

  it('failed: 조회/호출 실패를 사유로 안내', () => {
    const msg = geocodeNotice('failed');
    expect(msg).toContain('주소를 찾지 못했거나');
  });

  it('미지의 값도 안내를 유지한다(서버가 사유를 추가해도 조용히 사라지지 않도록)', () => {
    expect(geocodeNotice('rate_limited')).toContain('좌표(위도·경도)를 파생하지 못했습니다');
  });
});
