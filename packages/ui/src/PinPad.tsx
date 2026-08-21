// 온스크린 숫자 키패드 (frontend.md §2-1) — dumb/controlled: value in / change out.
//
// 월패드는 키보드 없는 공용 거치 단말이라 네이티브 `<input>` 로는 PIN 을 받을 수 없다. 키패드를
// **얹는** 게 아니라 input 을 **대체**하는 것이 요점 — input 이 남아 있으면 탭하는 순간 OS 가상
// 키보드가 뜨고(`autoFocus` 면 열자마자 뜬다), 그게 원래 문제였다. 여기엔 입력 요소가 없고
// 자릿수만 dot 으로 표시한다.
//
// 셔플 키패드(자릿수 무작위 배치)는 **미채택** — 뱅킹 앱 관행이지만 세대 내 단말이고,
// 프로필 모델이 고령·인지수준을 1급 필드로 다루는 시스템에서 근육기억 파괴는 실비용이다.
//
// 자동 제출 없음: PIN 이 4~6 **가변** 길이라(auth.md) 어느 자릿수에서도 자동 제출이 안전하지
// 않다 — 4 에서 보내면 5·6자리 사용자의 앞 4자리가 오제출되고, 6 에서만 보내면 짧은 PIN 은
// 혜택이 없다. 확인은 호출자가 버튼으로 받는다.
import type { CSSProperties } from 'react';

export const PIN_MIN = 4;
export const PIN_MAX = 6;

export type PinKey = number | 'back' | 'clear';

/**
 * 키 입력 → 다음 PIN 문자열(순수 함수 — DOM 없이 검증 가능).
 * 숫자는 max 까지만 누적(초과 입력은 조용히 무시, 화면이 안 변해 사용자가 알아챈다).
 */
export function applyPinKey(current: string, key: PinKey, max: number = PIN_MAX): string {
  if (key === 'clear') return '';
  if (key === 'back') return current.slice(0, -1);
  if (!Number.isInteger(key) || key < 0 || key > 9) return current;
  return current.length >= max ? current : current + String(key);
}

/** 전화식 3×4 배치 — 도어락·ATM 관례. 좌하=지움, 우하=전체 지움. */
const ROWS: PinKey[][] = [
  [1, 2, 3],
  [4, 5, 6],
  [7, 8, 9],
  ['back', 0, 'clear'],
];

const KEY_LABEL: Record<string, string> = { back: '⌫', clear: '전체 지움' };

export function PinPad({
  value, onChange, disabled = false, max = PIN_MAX, style,
}: {
  value: string;
  onChange: (next: string) => void;
  disabled?: boolean;
  max?: number;
  style?: CSSProperties;
}) {
  return (
    <div className="pinpad" style={style}>
      {/* 입력 자릿수만 노출 — 값은 어깨너머로 읽히지 않는다. */}
      <div className="pinpad-dots" role="status" aria-label={`${value.length}자리 입력됨`}>
        {Array.from({ length: max }, (_, i) => (
          <span key={i} className={`pinpad-dot${i < value.length ? ' filled' : ''}`} />
        ))}
      </div>
      <div className="pinpad-keys">
        {ROWS.flat().map((k) => (
          <button
            key={String(k)}
            type="button"
            className={`pinpad-key${typeof k === 'string' ? ' aux' : ''}`}
            disabled={disabled || (k === 'back' && !value) || (k === 'clear' && !value)}
            aria-label={typeof k === 'string' ? (k === 'back' ? '한 자리 지움' : '전체 지움') : String(k)}
            onClick={() => onChange(applyPinKey(value, k, max))}
          >
            {typeof k === 'string' ? KEY_LABEL[k] : k}
          </button>
        ))}
      </div>
    </div>
  );
}
