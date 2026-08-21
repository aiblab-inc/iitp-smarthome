// 복합 기기 상세의 **표면 셸**(§11-6) — 웹 소유. 본문은 공유 `DeviceDetailView` 가 그린다(R1).
//
// 웹은 모달을 쓴다: 우측 pane 이 이미 ~42% 폭이라 여기에 드로어를 또 겹치면 남는 폭이 없고,
// admin 화면의 "생성·편집 = 모달"(§11-10 공통 패턴)과도 결이 같다. 월패드는 풀캔버스라 다른
// 셸을 고를 수 있고, 그래서 셸을 공유 패키지에 두지 않았다.
import { useEffect, useRef } from 'react';
import { DeviceDetailView, deviceDisplayName, type ControlIntent } from '@omnihub/ui';
import type { DeviceStateMap } from '@omnihub/ui';
import type { AssignedDevice } from './DeviceCard';

export function DeviceDetailModal({
  device, states, pending, onControl, onClose,
}: {
  device: AssignedDevice;
  states: DeviceStateMap;
  pending: ReadonlySet<string>;
  onControl: (d: AssignedDevice, intent: ControlIntent) => void;
  onClose: () => void;
}) {
  const panelRef = useRef<HTMLDivElement>(null);

  // Esc 닫기 + 열릴 때 패널로 포커스 이동(스크린리더·키보드 진입점).
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') onClose(); };
    document.addEventListener('keydown', onKey);
    panelRef.current?.focus();
    return () => document.removeEventListener('keydown', onKey);
  }, [onClose]);

  return (
    <div className="dev-modal-backdrop" onClick={onClose}>
      <div
        className="dev-modal"
        role="dialog"
        aria-modal="true"
        aria-label={`${deviceDisplayName(device)} 상세`}
        tabIndex={-1}
        ref={panelRef}
        onClick={(e) => e.stopPropagation()}
      >
        <div className="dev-modal-head">
          <span className="dev-modal-title">{deviceDisplayName(device)}</span>
          <button type="button" className="dev-modal-close" onClick={onClose} aria-label="닫기">✕</button>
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
