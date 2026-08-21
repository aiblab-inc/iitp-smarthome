import { describe, it, expect } from 'vitest';
import { applyPinKey, PIN_MIN, PIN_MAX } from './PinPad';

describe('applyPinKey — 키패드 입력 규칙', () => {
  it('숫자는 뒤에 붙는다', () => {
    expect(applyPinKey('', 1)).toBe('1');
    expect(applyPinKey('12', 3)).toBe('123');
    expect(applyPinKey('12', 0)).toBe('120');   // 0 도 정상 자릿수
  });

  it('max 를 넘는 입력은 무시된다(값이 안 변해 사용자가 알아챈다)', () => {
    expect(applyPinKey('123456', 7)).toBe('123456');
    expect(applyPinKey('1234', 5, 4)).toBe('1234');
  });

  it('back 은 한 자리만 지우고, 빈 값에서는 no-op', () => {
    expect(applyPinKey('123', 'back')).toBe('12');
    expect(applyPinKey('', 'back')).toBe('');
  });

  it('clear 는 전부 지운다', () => {
    expect(applyPinKey('123456', 'clear')).toBe('');
    expect(applyPinKey('', 'clear')).toBe('');
  });

  it('숫자 범위 밖은 무시(잘못된 호출에 값이 오염되지 않게)', () => {
    expect(applyPinKey('12', 10 as never)).toBe('12');
    expect(applyPinKey('12', -1 as never)).toBe('12');
    expect(applyPinKey('12', 1.5 as never)).toBe('12');
  });

  it('순수 함수 — 같은 입력이면 같은 출력, 입력 문자열 불변', () => {
    const before = '123';
    expect(applyPinKey(before, 4)).toBe(applyPinKey(before, 4));
    expect(before).toBe('123');
  });

  it('4~6 가변 길이 전제 — 어느 자릿수도 자동 제출 지점이 아니다', () => {
    // 자동 제출을 넣으면 4에서 5·6자리 PIN 의 앞 4자리가 오제출된다.
    // 이 상수 쌍이 같아지면(고정 길이가 되면) 자동 제출을 재검토할 수 있다.
    expect(PIN_MIN).toBe(4);
    expect(PIN_MAX).toBe(6);
    expect(PIN_MIN).not.toBe(PIN_MAX);
  });
});

describe('실사용 시퀀스', () => {
  const type = (seq: (number | 'back' | 'clear')[]) =>
    seq.reduce<string>((acc, k) => applyPinKey(acc, k), '');

  it('오타 후 지우고 다시 — 5자리 PIN', () => {
    expect(type([1, 2, 9, 'back', 3, 4, 5])).toBe('12345');
  });

  it('전체 지움 후 재입력', () => {
    expect(type([1, 2, 3, 4, 'clear', 9, 8, 7, 6])).toBe('9876');
  });

  it('연타로 max 초과 시도 — 6자리에서 멈춘다', () => {
    expect(type([1, 1, 1, 1, 1, 1, 1, 1, 1])).toBe('111111');
  });
});
