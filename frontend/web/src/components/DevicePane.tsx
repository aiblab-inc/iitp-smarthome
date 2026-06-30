// 우측 기기 패널(§11-6) — 공간 탭 + 기기 카드 그리드. 직접조작=낙관/롤백(§8), 서버 확정은 device_state.
// 미할당(commissioned-but-unassigned) 기기는 "미할당" 탭으로 포함(§11 M4 배정 전 가시화).
// 평면도 = 패널 내 [그리드|평면도] 뷰 토글(§11-6 확정 2026-06-29) — 평면도 존재 시에만 토글 노출(없으면 그리드 폴백).
import { useEffect, useMemo, useState } from 'react';
import { useDeviceStore, FloorplanView, deviceTypeToIcon, type CartesianData, type FloorplanPin } from '@omnihub/ui';
import { apiGet } from '../api';
import { useWS } from '../WSContext';
import { DeviceCard, type AssignedDevice } from './DeviceCard';

interface Space { id: string; name: string; }
interface Placement { node_id: string; x: number; y: number; }

interface UnassignedItem {
  node_id: string;
  metadata?: {
    info?: { product_name?: string };
    endpoints?: { ep: number; device_type: number; clusters?: { cl: number }[] }[];
  };
}

const UNASSIGNED = '__unassigned__';
// 웹 개요 평면도 핀 반경(m) — 좁은 패널 "개요 보조"에 맞춘 확정값(월패드 풀 캔버스는 프리미티브 기본 0.34).
const FP_PIN_RADIUS = 0.24;

// 미할당 카탈로그 → 카드 모델. 제어 가능 엔드포인트(OnOff cl6 보유)를 우선, 없으면 첫 ep.
function unassignedToCard(u: UnassignedItem): AssignedDevice {
  const eps = u.metadata?.endpoints ?? [];
  const ctrl = eps.find((e) => e.clusters?.some((c) => c.cl === 6)) ?? eps[0];
  return {
    node_id: u.node_id,
    endpoint_id: ctrl?.ep ?? 1,
    label: u.metadata?.info?.product_name || u.node_id,
    space_id: '',
    device_type: ctrl?.device_type ?? 0,
  };
}

export function DevicePane() {
  const ws = useWS();
  const states = useDeviceStore(ws.store);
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
  const pins = useMemo<FloorplanPin[]>(() => {
    const byNode = new Map<string, AssignedDevice>();
    for (const d of devices) if (!byNode.has(d.node_id)) byNode.set(d.node_id, d);
    const out: FloorplanPin[] = [];
    for (const p of placements) {
      const d = byNode.get(p.node_id);
      if (!d) continue; // 미할당·stale placement 는 건너뜀
      const raw = states[ws.store.key(d.node_id, d.endpoint_id, 6, 'onOff')];
      out.push({
        key: `${d.node_id}:${d.endpoint_id}`,
        node_id: d.node_id,
        ep: d.endpoint_id,
        x: p.x,
        y: p.y,
        type: deviceTypeToIcon(d.device_type),
        label: d.label,
        on: raw == null ? null : Boolean(raw),
      });
    }
    return out;
  }, [placements, devices, states, ws.store]);

  const onToggle = (d: AssignedDevice, on: boolean) => {
    ws.store.optimistic(d.node_id, d.endpoint_id, 6, 'onOff', on ? 1 : 0, 2000, () => {
      setError(`${d.label || d.node_id} 응답 없음 — 이전 상태로 복원`);
      setTimeout(() => setError(null), 3000);
    });
    ws.sendControl({ node_id: d.node_id, ep: d.endpoint_id, cl: 6, command: on ? 'on' : 'off' });
  };

  // 핀 클릭 = 간단기기 on/off 토글(현재 상태 반전). 방 클릭 = 그리드로 전환 + 해당 공간 탭 선택.
  const onPinClick = (pin: FloorplanPin) => {
    const d = devices.find((x) => x.node_id === pin.node_id && x.endpoint_id === pin.ep);
    if (d) onToggle(d, !(pin.on === true));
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
              shown.map((d) => (
                <DeviceCard key={`${d.node_id}:${d.endpoint_id}`} device={d} states={states} onToggle={onToggle} />
              ))
            )}
          </div>
        </>
      )}
      {error && <div className="device-error">{error}</div>}
    </div>
  );
}
