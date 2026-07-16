import { describe, it, expect } from 'vitest';
import { formatExtTemplate, extLabel, extItems, extChartPoints, type ExtUIWidget } from './extUI';

// D32 선언적 렌더러의 순수 로직 — 템플릿 치환·라벨 해석·배열 바인딩·차트 포인트 추출.
describe('extUI 데이터 바인딩', () => {
  it('formatExtTemplate — {field} 치환, 미존재/널은 —, 객체는 JSON', () => {
    const data = { temp: 23.5, pty_condition: '맑음', nested: { a: 1 }, empty: '' };
    expect(formatExtTemplate('기온: {temp}°C, {pty_condition}', data)).toBe('기온: 23.5°C, 맑음');
    expect(formatExtTemplate('{missing}/{empty}', data)).toBe('—/—');
    expect(formatExtTemplate('{nested}', data)).toBe('{"a":1}');
    // 치환 실패가 원문 {field} 를 남기지 않는다(프롬프트 SafeFormatter 와 달리 UI 는 — 표기)
    expect(formatExtTemplate('', data)).toBe('');
  });

  it('extLabel — ko 우선, en 폴백, 없으면 fallback', () => {
    expect(extLabel({ ko: '기온', en: 'Temp' }, 'temp')).toBe('기온');
    expect(extLabel({ en: 'Temp' }, 'temp')).toBe('Temp');
    expect(extLabel(undefined, 'temp')).toBe('temp');
  });

  it('extItems — item_field 가 객체 배열일 때만, 비객체 항목 필터', () => {
    const w: ExtUIWidget = { widget: 'list', slot: 's', item_field: 'hours' };
    expect(extItems(w, { hours: [{ at: '13시' }, 'junk', { at: '14시' }] })).toHaveLength(2);
    expect(extItems(w, { hours: 'not-array' })).toEqual([]);
    expect(extItems(w, {})).toEqual([]);
    expect(extItems({ widget: 'list', slot: 's' }, { hours: [{}] })).toEqual([]); // item_field 미선언
  });

  it('extChartPoints — y 수치만(문자 수치 수용), x·y 미선언이면 빈 배열', () => {
    const w: ExtUIWidget = { widget: 'chart', slot: 's', item_field: 'hours', x: 'at', y: 'temp' };
    const data = { hours: [{ at: '13시', temp: 23 }, { at: '14시', temp: '24.5' }, { at: '15시', temp: '흐림' }] };
    expect(extChartPoints(w, data)).toEqual([
      { x: '13시', y: 23 },
      { x: '14시', y: 24.5 },
    ]);
    expect(extChartPoints({ widget: 'chart', slot: 's', item_field: 'hours' }, data)).toEqual([]);
  });
});
