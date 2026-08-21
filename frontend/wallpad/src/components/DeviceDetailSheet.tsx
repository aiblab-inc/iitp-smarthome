// 복합 기기 상세의 **표면 셸**(§11-6) — 월패드 소유. 본문은 공유 `DeviceDetailView` 가 그린다(R1).
//
// 웹은 좁은 pane 이라 작은 모달이지만, 월패드는 풀 캔버스 + 터치라 **중앙 시트**로 크게 띄운다
// (넓은 타깃·큰 글자). 같은 본문에 셸만 다르게 씌우는 것이 셸을 공유 패키지에 두지 않은 이유다.
//
// Esc 대신 배경 탭·닫기 버튼이 1차 닫기 수단이다(키오스크엔 키보드가 없다).
import { useEffect } from 'react';
import { DeviceDetailView, deviceDisplayName, type ControlIntent, type DeviceCardModel, type DeviceStateMap } from '@omnihub/ui';

export function DeviceDetailSheet({
  device, states, pending, onControl, onClose,
}: {
  device: DeviceCardModel;
  states: DeviceStateMap;
  pending: ReadonlySet<string>;
  onControl: (d: DeviceCardModel, intent: ControlIntent) => void;
  onClose: () => void;
}) {
  // 무활동 자동 닫힘 — 공용 단말이라 열어둔 채 자리를 뜨면 다음 사람에게 남는다.
  // 조작(제어 발사)마다 타이머를 되감는다.
  useEffect(() => {
    const t = setTimeout(onClose, IDLE_CLOSE_MS);
    return () => clearTimeout(t);
  }, [onClose, pending]);

  return (
    <div className="wp-sheet-scrim" onClick={onClose}>
      <div
        className="wp-sheet"
        role="dialog"
        aria-modal="true"
        aria-label={`${deviceDisplayName(device)} 상세`}
        onClick={(e) => e.stopPropagation()}
      >
        <div className="wp-sheet-head">
          <span className="wp-sheet-title">{deviceDisplayName(device)}</span>
          <button type="button" className="wp-sheet-close" onClick={onClose} aria-label="닫기">닫기</button>
        </div>
        <DeviceDetailView
          device={device}
          states={states}
          pending={pending}
          onControl={(_d, intent) => onControl(device, intent)}
        />
      </div>
    </div>
  );
}

/** 공용 단말 무활동 자동 닫힘(chat 드로어 타임아웃과 같은 취지, §2-1). */
const IDLE_CLOSE_MS = 60_000;
