// 셸 헤더 승격 배지(§11-1) — critical 승격(공간/기기 삭제 등) 활성 시 잔여 시간을 가시화한다.
// 승격 전엔 렌더 없음. 잔여 ≤60s = 만료 임박 경고 스타일. 정보성 only(액션 없음).
import { useElevationSeconds } from '../elevation';

export function ElevationBadge() {
  const secs = useElevationSeconds();
  if (secs == null) return null;
  const m = Math.floor(secs / 60);
  const s = secs % 60;
  const warn = secs <= 60;
  return (
    <span
      className={`shell-elev${warn ? ' warn' : ''}`}
      title="보안 승격 활성 — 추가 인증 없이 파괴적 작업(공간·기기 삭제 등) 가능. 만료 시 자동 재인증."
    >
      🔓 보안 확인됨 · {m}:{String(s).padStart(2, '0')}
    </span>
  );
}
