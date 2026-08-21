// 우측 기기 패널(§11-6) — 공간 탭 + 기기 카드 그리드. 직접조작=낙관/롤백(§8), 서버 확정은 device_state.
// 미할당(commissioned-but-unassigned) 기기는 "미할당" 탭으로 포함(§11 M4 배정 전 가시화).
// 평면도 = 패널 내 [그리드|평면도] 뷰 토글(§11-6 확정 2026-06-29) — 평면도 존재 시에만 토글 노출(없으면 그리드 폴백).
import { useEffect, useMemo, useState } from 'react';
import { useDeviceStore, useDevicePending, hasDetail, FloorplanView, unassignedToCard, buildDevicePins, type ControlIntent, type CartesianData, type FloorplanPin, type Placement, type UnassignedItem } from '@omnihub/ui';
import { apiGet } from '../api';
import { useWS } from '../WSContext';
import { DeviceCard, type AssignedDevice } from './DeviceCard';
import { DeviceDetailModal } from './DeviceDetailModal';

interface Space { id: string; name: string; }

const UNASSIGNED = '__unassigned__';
// 웹 개요 평면도 핀 반경(m) — 좁은 패널 "개요 보조"에 맞춘 확정값(월패드 풀 캔버스는 프리미티브 기본 0.34).
const FP_PIN_RADIUS = 0.24;

export function DevicePane() {
  const ws = useWS();
  const states = useDeviceStore(ws.store);
  const pending = useDevicePending(ws.store);
  // 상세를 연 기기(복합 기기만). 카드는 개요, 조작은 열어서 — §11-6 2단 구조.
  const [detail, setDetail] = useState<AssignedDevice | null>(null);
  const [spaces, setSpaces] = useState<Space[]>([]);
  const [devices, setDevices] = useState<AssignedDevice[]>([]);
  const [unassigned, setUnassigned] = useState<AssignedDevice[]>([]);
  const [activeTab, setActiveTab] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  // 평면도 뷰
  const [mode, setMode] = useState<'grid' | 'floorplan'>('grid');
  const [floorplan, setFloorplan] = useState<CartesianData | null>(null);
  const [placements, setPlacements] = useState<Placement[]>([]);

  const loadSpaces = () => apiGet<Space[]>('/api/spaces').then((d) => setSpaces(d ?? [])).catch(() => {});
  const loadDevices = () =>
    apiGet<{ assigned: AssignedDevice[]; unassigned: UnassignedItem[] }>('/api/devices')
      .then((d) => {
        setDevices(d.assigned ?? []);
        setUnassigned((d.unassigned ?? []).map(unassignedToCard));
      })
      .catch(() => {});

  useEffect(() => { loadSpaces(); loadDevices(); }, []);

  // 평면도 geometry/placements 로드(없으면 null/[] → 토글 미노출·그리드 폴백). scope-aware live-bound 재fetch.
  const loadFloorplan = () =>
    apiGet<{ data: CartesianData; version: number }>('/api/floorplan')
      .then((r) => setFloorplan(r.data))
      .catch(() => setFloorplan(null)); // 404 = 미작성
  const loadPlacements = () =>
    apiGet<{ placements: Placement[] }>('/api/placements')
      .then((r) => setPlacements(r.placements ?? []))
      .catch(() => setPlacements([]));

  useEffect(() => { loadFloorplan(); loadPlacements(); }, []);
  useEffect(
    () => ws.onFloorplan((m) => { if (m.scope === 'geometry') loadFloorplan(); else loadPlacements(); }),
    [ws]
  );
  // 기기 레지스트리(공간배정·라벨·신규등록) 변경 → 기기 목록 refetch(그리드 재그룹·핀 라벨·신규 핀).
  useEffect(() => ws.onDeviceRegistry(() => loadDevices()), [ws]);

  const tabs = [
    ...spaces.map((s) => ({ id: s.id, name: s.name })),
    ...(unassigned.length ? [{ id: UNASSIGNED, name: `미할당 ${unassigned.length}` }] : []),
  ];
  // 기본 탭: 할당 기기가 있으면 첫 공간, 없으면 미할당(커미셔닝된 기기 즉시 가시화).
  const defaultTab = devices.length ? (spaces[0]?.id ?? null) : (unassigned.length ? UNASSIGNED : spaces[0]?.id ?? null);
  const currentTab = activeTab ?? defaultTab;
  const shown = currentTab === UNASSIGNED ? unassigned : devices.filter((d) => d.space_id === currentTab);

  // 평면도 핀 = placement(x/y) ⋈ 할당 기기(node_id→ep/label/type) + store 상태(on/off). device_state 변경 시 자동 재렌더.
  // 공유 조립기(§11-6 R1). 개요 패널은 unassigned 앰버 미표시(flagUnassigned 생략 → 표시 불변).
  const pins = useMemo<FloorplanPin[]>(
    () => buildDevicePins(placements, devices, states, ws.store.key),
    [placements, devices, states, ws.store],
  );

  const onToggle = (d: AssignedDevice, on: boolean) => {
    ws.store.optimistic(d.node_id, d.endpoint_id, 6, 'onOff', on ? 1 : 0, 2000, () => {
      setError(`${d.label || d.node_id} 응답 없음 — 이전 상태로 복원`);
      setTimeout(() => setError(null), 3000);
    });
    ws.sendControl({ node_id: d.node_id, ep: d.endpoint_id, cl: 6, command: on ? 'on' : 'off' });
  };

  // 상세 컨트롤 발사 — 낙관 투영(공유 intent 가 실어 온다) 후 전송. 투영이 비면 전송만 한다
  // (setpointRaiseLower 처럼 현재값을 모르면 낙관을 만들 수 없는 상대 명령).
  const onControl = (d: AssignedDevice, intent: ControlIntent) => {
    for (const o of intent.optimistic) {
      ws.store.optimistic(d.node_id, d.endpoint_id, o.cl, o.attribute, o.value, 2000, () => {
        setError(`${d.label || d.node_id} 응답 없음 — 이전 상태로 복원`);
        setTimeout(() => setError(null), 3000);
      });
    }
    ws.sendControl({ node_id: d.node_id, ep: d.endpoint_id, cl: intent.cl, command: intent.command, value: intent.value });
  };

  // 카드 클릭 = 복합 기기면 상세 열기. 토글 버튼 클릭은 제외(카드 내부 위젯이 우선).
  const onCardClick = (d: AssignedDevice, e: React.MouseEvent | React.KeyboardEvent) => {
    if ((e.target as HTMLElement).closest('.dev-toggle')) return;
    if (hasDetail(d, states)) setDetail(d);
  };

  // 핀 클릭 = 간단기기 on/off 토글(현재 상태 반전). 방 클릭 = 그리드로 전환 + 해당 공간 탭 선택.
  const onPinClick = (pin: FloorplanPin) => {
    const d = devices.find((x) => x.node_id === pin.node_id && x.endpoint_id === pin.ep);
    if (!d) return;
    if (hasDetail(d, states)) setDetail(d);       // 복합기기 = 카드 오픈
    else onToggle(d, !(pin.on === true));          // 간단기기 = 토글
  };
  const onRoomClick = (spaceId: string) => { setActiveTab(spaceId); setMode('grid'); };

  return (
    <div className="device-pane">
      <div className="pane-head">
        <span className="pane-title">기기</span>
        {floorplan && (
          <div className="view-toggle">
            <button className={mode === 'grid' ? 'active' : ''} onClick={() => setMode('grid')}>그리드</button>
            <button className={mode === 'floorplan' ? 'active' : ''} onClick={() => setMode('floorplan')}>평면도</button>
          </div>
        )}
        <span className={`ws-dot${ws.connected ? ' on' : ''}`} title={ws.connected ? '실시간 연결됨' : '연결 끊김'}>●</span>
      </div>

      {floorplan && mode === 'floorplan' ? (
        <div className="fp-surface">
          <FloorplanView
            data={floorplan}
            pins={pins}
            spaces={spaces}
            selectedSpaceId={currentTab === UNASSIGNED ? null : currentTab}
            onRoomClick={onRoomClick}
            onPinClick={onPinClick}
            pinRadius={FP_PIN_RADIUS}
          />
        </div>
      ) : (
        <>
          <div className="space-tabs">
            {tabs.map((t) => (
              <button
                key={t.id}
                className={`space-tab${currentTab === t.id ? ' active' : ''}${t.id === UNASSIGNED ? ' unassigned' : ''}`}
                onClick={() => setActiveTab(t.id)}
              >
                {t.name}
              </button>
            ))}
          </div>
          <div className="device-grid">
            {shown.length === 0 ? (
              <div className="device-empty">
                {currentTab === UNASSIGNED ? '미할당 기기가 없습니다' : '이 공간에 등록된 기기가 없습니다'}
              </div>
            ) : (
              shown.map((d) => {
                const openable = hasDetail(d, states);
                return (
                  <div
                    key={`${d.node_id}:${d.endpoint_id}`}
                    className={`dev-card-slot${openable ? ' openable' : ''}`}
                    role={openable ? 'button' : undefined}
                    tabIndex={openable ? 0 : undefined}
                    aria-label={openable ? `${d.label || d.node_id} 상세 열기` : undefined}
                    onClick={(e) => onCardClick(d, e)}
                    onKeyDown={(e) => { if (openable && (e.key === 'Enter' || e.key === ' ')) { e.preventDefault(); onCardClick(d, e); } }}
                  >
                    <DeviceCard device={d} states={states} onToggle={onToggle} />
                  </div>
                );
              })
            )}
          </div>
        </>
      )}
      {error && <div className="device-error">{error}</div>}
      {detail && (
        <DeviceDetailModal
          device={detail}
          states={states}
          pending={pending}
          onControl={onControl}
          onClose={() => setDetail(null)}
        />
      )}
    </div>
  );
}
