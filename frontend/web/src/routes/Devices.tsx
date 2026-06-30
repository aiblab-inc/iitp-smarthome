// 기기 배정·배치 (resident 가시, §11-7 — 2026-06-30 /admin/spaces에서 분리). 2-모드(배치 | 목록).
// 배치=핀 드래그(평면도 위·평면도 미작성 시 목록 유도), 목록=배정/라벨/공간변경/삭제(평면도 불요).
// 배정·라벨·핀 배치 = resident, 삭제 = critical 승급(인터셉터 §11-3). 공간 CRUD는 /admin/spaces(admin).
import { useEffect, useMemo, useRef, useState } from 'react';
import { NavLink, useParams } from 'react-router-dom';
import { useDeviceStore, FloorplanView, deviceTypeToIcon, deviceTypeToKo, getDeviceRoomId, type CartesianData, type FloorplanPin, type Room } from '@omnihub/ui';
import { apiGet, apiPut, apiDelete } from '../api';
import { useWS } from '../WSContext';
import type { AssignedDevice } from '../components/DeviceCard';
import { useToasts } from '../components/toast';

interface Space { id: string; name: string; }
interface Placement { node_id: string; x: number; y: number; }

// 미등록(커미셔닝됐으나 라벨 없는) 기기 카탈로그(state:device:unassigned) → 등록 카드.
interface UnassignedItem {
  node_id: string;
  metadata?: { info?: { product_name?: string }; endpoints?: { ep: number; device_type: number; clusters?: { cl: number }[] }[] };
}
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

// 우선순위·빈도순: 핀 배치(주 작업·기본) > 목록(보조·평면도 불요).
const MODES: { seg: string; label: string }[] = [
  { seg: '', label: '배치' },
  { seg: 'list', label: '목록' },
];

export function Devices() {
  const { mode } = useParams<{ mode?: string }>();
  const active = mode ?? '';

  return (
    <div className="admin-screen">
      <div className="admin-head">
        <h2>기기</h2>
        <div className="view-toggle">
          {MODES.map((m) => (
            <NavLink
              key={m.seg}
              to={`/devices${m.seg ? `/${m.seg}` : ''}`}
              end
              className={({ isActive }) => (isActive ? 'active' : '')}
            >
              {m.label}
            </NavLink>
          ))}
        </div>
      </div>
      {active === 'list' ? <DeviceList /> : <PinPlacement />}
    </div>
  );
}

// 목록 모드(M4) — 기기 배정/라벨/공간변경/삭제. 평면도 불요. 공간 선택은 read-only(GET /api/spaces).
// 공간 CRUD는 /admin/spaces(admin) 소관 — 여기선 기존 공간으로의 배정만.
function DeviceList() {
  const [spaces, setSpaces] = useState<Space[]>([]);
  const [devices, setDevices] = useState<AssignedDevice[]>([]);
  const [unassigned, setUnassigned] = useState<AssignedDevice[]>([]);
  const { push } = useToasts();

  const loadSpaces = () => apiGet<Space[]>('/api/spaces').then((s) => setSpaces(s ?? [])).catch(() => {});
  const loadDevices = () =>
    apiGet<{ assigned: AssignedDevice[]; unassigned: UnassignedItem[] }>('/api/devices')
      .then((d) => { setDevices(d.assigned ?? []); setUnassigned((d.unassigned ?? []).map(unassignedToCard)); })
      .catch(() => {});
  useEffect(() => { loadSpaces(); loadDevices(); }, []);

  const epPut = (d: AssignedDevice, body: Record<string, unknown>) => apiPut(`/api/devices/${d.node_id}/${d.endpoint_id}`, body);

  const setLabel = (d: AssignedDevice, label: string) => {
    setDevices((p) => p.map((x) => (x.node_id === d.node_id && x.endpoint_id === d.endpoint_id ? { ...x, label } : x)));
    if (label.trim()) epPut(d, { label: label.trim() }).catch(() => { push('err', '이름 저장 실패'); loadDevices(); });
  };
  const setSpace = (d: AssignedDevice, space_id: string) => {
    setDevices((p) => p.map((x) => (x.node_id === d.node_id && x.endpoint_id === d.endpoint_id ? { ...x, space_id } : x)));
    epPut(d, { space_id }).then(() => push('info', '공간 변경됨')).catch(() => { push('err', '공간 변경 실패'); loadDevices(); });
  };
  // 삭제 = critical(서버 403 → 승급 인터셉터 §11-3가 모달·재개).
  const deleteDevice = (d: AssignedDevice) => {
    if (!window.confirm(`'${d.label || d.node_id}' 기기를 삭제할까요?\n등록이 제거됩니다(복구하려면 재커미셔닝 필요).`)) return;
    apiDelete(`/api/devices/${d.node_id}`)
      .then(() => { loadDevices(); push('info', '기기 삭제됨'); })
      .catch((e) => push('err', String(e).includes('403') ? '보안 확인 취소됨' : '삭제 실패'));
  };
  const assign = (card: AssignedDevice, label: string, spaceId: string) => {
    const v = label.trim() || card.label;
    const body: Record<string, unknown> = { label: v };
    if (spaceId) body.space_id = spaceId;
    epPut(card, body).then(() => { loadDevices(); push('info', `${v} 배정됨`); }).catch(() => push('err', '배정 실패'));
  };

  return (
    <div className="list-mode">
      <section className="list-section">
        <div className="list-section-head"><h3>기기 {devices.length}{unassigned.length ? ` · 미할당 ${unassigned.length}` : ''}</h3></div>
        {devices.map((d) => (
          <div key={`${d.node_id}:${d.endpoint_id}`} className="list-row">
            <input className="fp-editor-input list-grow" defaultValue={d.label} onBlur={(e) => e.target.value !== d.label && setLabel(d, e.target.value)} placeholder="기기 이름" />
            <span className="list-dim list-type">{deviceTypeToKo(d.device_type)}</span>
            <select className="list-select" value={d.space_id || ''} onChange={(e) => setSpace(d, e.target.value)}>
              <option value="">미지정</option>
              {spaces.map((s) => <option key={s.id} value={s.id}>{s.name}</option>)}
            </select>
            <button className="btn-danger-sm" onClick={() => deleteDevice(d)}>삭제</button>
          </div>
        ))}
        {devices.length === 0 && unassigned.length === 0 && <div className="admin-note">기기가 없습니다. 모바일 앱에서 커미셔닝하면 여기에 나타납니다.</div>}
        {unassigned.length > 0 && <div className="list-subhead">미할당 (커미셔닝됨 — 이름·공간 부여)</div>}
        {unassigned.map((u) => <AssignRow key={`${u.node_id}:${u.endpoint_id}`} card={u} spaces={spaces} onAssign={assign} />)}
      </section>
    </div>
  );
}

// 미할당 기기 배정 행(자체 이름·공간 입력).
function AssignRow({ card, spaces, onAssign }: { card: AssignedDevice; spaces: Space[]; onAssign: (c: AssignedDevice, label: string, spaceId: string) => void }) {
  const [label, setLabel] = useState('');
  const [space, setSpace] = useState('');
  return (
    <div className="list-row">
      <span className="list-grow list-dim">{card.label} <span className="list-type">{deviceTypeToKo(card.device_type)}</span></span>
      <input className="fp-editor-input list-input" value={label} onChange={(e) => setLabel(e.target.value)} placeholder={card.label} />
      <select className="list-select" value={space} onChange={(e) => setSpace(e.target.value)}>
        <option value="">공간(선택)</option>
        {spaces.map((s) => <option key={s.id} value={s.id}>{s.name}</option>)}
      </select>
      <button className="fp-editor-addbtn" onClick={() => onAssign(card, label, space)}>배정</button>
    </div>
  );
}

// 핀 배치 — 기존 도면 backdrop(geometry 잠금) + 기기 핀 드래그(x/y만, space_id 불변). placement=시각 오버레이.
// 평면도 작성은 admin(/admin/spaces/structure) 소관 — resident는 기존 도면 위 배치만. 도면 부재 시 목록으로 유도.
function PinPlacement() {
  const ws = useWS();
  const states = useDeviceStore(ws.store);
  const [floorplan, setFloorplan] = useState<CartesianData | null>(null);
  const [fpLoaded, setFpLoaded] = useState(false); // 첫 GET 완료 latch — 로딩 중 CTA 플래시 방지. WS 재로드엔 불변(in-place 갱신).
  const [placements, setPlacements] = useState<Placement[]>([]);
  const [devices, setDevices] = useState<AssignedDevice[]>([]);
  const [unregistered, setUnregistered] = useState<AssignedDevice[]>([]);
  const [spaces, setSpaces] = useState<Space[]>([]);
  const [selected, setSelected] = useState<FloorplanPin | null>(null);
  const [labelDraft, setLabelDraft] = useState('');
  const { push: pushToast } = useToasts(); // 전역 토스트 레인(§11-7) — 기존 pushToast(type,text) 시그니처 호환

  const loadFloorplan = () =>
    apiGet<{ data: CartesianData }>('/api/floorplan').then((r) => setFloorplan(r.data)).catch(() => setFloorplan(null)).finally(() => setFpLoaded(true));
  const loadPlacements = () =>
    apiGet<{ placements: Placement[] }>('/api/placements').then((r) => setPlacements(r.placements ?? [])).catch(() => setPlacements([]));
  const loadDevices = () =>
    apiGet<{ assigned: AssignedDevice[]; unassigned: UnassignedItem[] }>('/api/devices')
      .then((r) => { setDevices(r.assigned ?? []); setUnregistered((r.unassigned ?? []).map(unassignedToCard)); })
      .catch(() => {});
  const loadSpaces = () => apiGet<Space[]>('/api/spaces').then((s) => setSpaces(s ?? [])).catch(() => {});

  useEffect(() => { loadFloorplan(); loadPlacements(); loadDevices(); loadSpaces(); }, []);
  useEffect(() => { setLabelDraft(selected?.label ?? ''); }, [selected]);
  useEffect(() => ws.onFloorplan((m) => { if (m.scope === 'geometry') loadFloorplan(); else loadPlacements(); }), [ws]);
  useEffect(() => ws.onDeviceRegistry(() => { loadDevices(); loadSpaces(); }), [ws]);

  const byNode = useMemo(() => {
    const map = new Map<string, AssignedDevice>();
    for (const d of devices) if (!map.has(d.node_id)) map.set(d.node_id, d);
    return map;
  }, [devices]);

  const pins = useMemo<FloorplanPin[]>(() => {
    const out: FloorplanPin[] = [];
    for (const p of placements) {
      const d = byNode.get(p.node_id);
      if (!d) continue;
      const raw = states[ws.store.key(d.node_id, d.endpoint_id, 6, 'onOff')];
      out.push({
        key: `${d.node_id}:${d.endpoint_id}`, node_id: d.node_id, ep: d.endpoint_id,
        x: p.x, y: p.y, type: deviceTypeToIcon(d.device_type), label: d.label,
        on: raw == null ? null : Boolean(raw),
        unassigned: !d.space_id, // 공간 미배정 → 앰버로 강조(방 안에 놓으면 자동 배정되어 해소)
      });
    }
    return out;
  }, [placements, byNode, states, ws.store]);

  // 미배치(할당됐으나 placement 없는) 기기 — 트레이.
  const placedNodes = useMemo(() => new Set(placements.map((p) => p.node_id)), [placements]);
  const unplaced = useMemo(() => devices.filter((d) => !placedNodes.has(d.node_id)), [devices, placedNodes]);
  // 통합 트레이 = 미배치(등록됨) + 미등록(커미셔닝됨). 사용자에겐 둘 다 "배치할 기기"로 동일 취급.
  // 라벨 없는 기기는 product_name 이 기본값(unassignedToCard), 배치 시 자동 등록 → 인스펙터에서 수정.
  const trayItems = useMemo(
    () => [
      ...unplaced.map((d) => ({ ...d, registered: true })),
      ...unregistered.map((d) => ({ ...d, registered: false })),
    ],
    [unplaced, unregistered]
  );

  const roomCentroid = (room: Room, fp: CartesianData) => {
    const pts = room.corners.map((pid) => fp.points[pid]).filter(Boolean) as { x: number; y: number }[];
    const xs = pts.map((p) => p.x), ys = pts.map((p) => p.y);
    return { x: (Math.min(...xs) + Math.max(...xs)) / 2, y: (Math.min(...ys) + Math.max(...ys)) / 2 };
  };

  const savePlacement = (nodeID: string, x: number, y: number) => {
    setPlacements((prev) => [...prev.filter((p) => p.node_id !== nodeID), { node_id: nodeID, x, y }]);
    apiPut(`/api/devices/${nodeID}/placement`, { x, y }).catch(() => {
      pushToast('err', '핀 저장 실패 — 새로고침'); loadPlacements();
    });
  };

  // 공간 배정(논리) — partial-update {space_id}. placement(시각)와 별개 API지만 UX에서 함께 처리.
  const assignSpace = (d: AssignedDevice, spaceId: string, spaceName?: string) => {
    setDevices((prev) => prev.map((x) => (x.node_id === d.node_id && x.endpoint_id === d.endpoint_id ? { ...x, space_id: spaceId } : x)));
    apiPut(`/api/devices/${d.node_id}/${d.endpoint_id}`, { space_id: spaceId })
      .then(() => pushToast('info', `${spaceName ?? '공간'}으로 배정됨`))
      .catch(() => { pushToast('err', '공간 배정 실패'); loadDevices(); });
  };

  // 핀을 방에 놓으면 그 방의 space_id 로 자동 배정(위치↔공간 연결). 방 밖이면 공간 유지.
  const linkSpaceByPosition = (pin: FloorplanPin, x: number, y: number) => {
    if (!floorplan) return;
    const roomId = getDeviceRoomId(x, y, floorplan.rooms, floorplan.points);
    if (!roomId) return;
    const room = floorplan.rooms.find((r) => r.id === roomId);
    const dev = byNode.get(pin.node_id);
    if (room?.space_id && dev && dev.space_id !== room.space_id) {
      assignSpace(dev, room.space_id, spaces.find((s) => s.id === room.space_id)?.name);
    }
  };

  const onPinDragEnd = (pin: FloorplanPin, x: number, y: number) => { savePlacement(pin.node_id, x, y); linkSpaceByPosition(pin, x, y); };

  // 트레이 배치 = 기기의 현재 공간 방 중심에 배치(없으면 캔버스 중앙). 자기 공간이면 재배정 없음.
  const placeFromTray = (d: AssignedDevice) => {
    if (!floorplan) return;
    const room = d.space_id ? floorplan.rooms.find((r) => r.space_id === d.space_id) : undefined;
    const c = room ? roomCentroid(room, floorplan) : { x: floorplan.width / 2, y: floorplan.height / 2 };
    savePlacement(d.node_id, c.x, c.y);
  };
  const removePin = (nodeID: string) => {
    setPlacements((prev) => prev.filter((p) => p.node_id !== nodeID));
    setSelected(null);
    apiDelete(`/api/devices/${nodeID}/placement`).catch(() => { loadPlacements(); });
  };

  // 선택 핀의 라벨 수정 — partial-update {label}(공유 인스펙터, §11-10).
  const saveLabel = () => {
    if (!selected) return;
    const v = labelDraft.trim();
    if (!v || v === selected.label) return;
    setDevices((prev) => prev.map((d) => (d.node_id === selected.node_id && d.endpoint_id === selected.ep ? { ...d, label: v } : d)));
    setSelected((s) => (s ? { ...s, label: v } : s));
    apiPut(`/api/devices/${selected.node_id}/${selected.ep}`, { label: v })
      .then(() => pushToast('info', '이름 저장됨'))
      .catch(() => { pushToast('err', '이름 저장 실패'); loadDevices(); });
  };

  // 미배치 기기 배치(통합) — 등록된 기기는 자기 공간 중심, 미등록은 product_name 으로 자동 등록 후 중앙 배치.
  // 라벨은 배치 후 인스펙터에서 수정. (미배치/미등록 구분 없이 동일 동작.)
  const placeItem = (item: AssignedDevice & { registered: boolean }) => {
    if (!floorplan) return;
    if (item.registered) { placeFromTray(item); return; }
    apiPut(`/api/devices/${item.node_id}/${item.endpoint_id}`, { label: item.label })
      .then(() => { savePlacement(item.node_id, floorplan.width / 2, floorplan.height / 2); pushToast('info', `${item.label} 추가됨`); loadDevices(); })
      .catch(() => { pushToast('err', '추가 실패'); });
  };

  // 첫 GET 완료 전에는 로딩 표시 — null 을 "없음"으로 단정해 CTA 를 플래시하지 않는다.
  if (!fpLoaded) return <div className="admin-body"><p className="admin-note">불러오는 중…</p></div>;

  if (!floorplan) {
    // 평면도 작성은 admin 소관(§11-7) — resident는 도면 배치 대신 목록 배정으로 유도.
    return (
      <div className="admin-body admin-empty-cta">
        <p className="admin-note">평면도가 아직 없습니다. 관리자가 평면도를 작성하면 기기를 도면 위에 배치할 수 있습니다. 그 전에는 목록에서 기기를 배정하세요.</p>
        <NavLink className="btn-cta" to="/devices/list">목록에서 배정하기 →</NavLink>
      </div>
    );
  }

  return (
    <div className="pin-layout">
      <div className="pin-tray">
        {selected && (
          <div className="pin-inspector">
            <div className="pin-inspector-cap">선택한 기기 · 이름 수정</div>
            <input
              className="fp-editor-input"
              value={labelDraft}
              onChange={(e) => setLabelDraft(e.target.value)}
              onBlur={saveLabel}
              onKeyDown={(e) => e.key === 'Enter' && saveLabel()}
              placeholder="기기 이름"
            />
            <button className="btn-danger-sm" onClick={() => removePin(selected.node_id)}>핀 제거</button>
          </div>
        )}
        <div className="pin-tray-title">미배치 기기 {trayItems.length}</div>
        {trayItems.length === 0 ? (
          <div className="admin-note">모든 기기가 배치됨</div>
        ) : (
          trayItems.map((d) => (
            <button
              key={`${d.node_id}:${d.endpoint_id}`}
              className="tray-item"
              onClick={() => placeItem(d)}
              title={d.registered ? '도면에 배치' : '커미셔닝된 신규 기기 — 배치 시 이 이름으로 자동 등록'}
            >
              + {d.label || d.node_id}{!d.registered && <span className="tray-new"> · 신규</span>}
            </button>
          ))
        )}
        <div className="admin-note" style={{ marginTop: 'auto' }}>기기를 눌러 도면에 추가하고, 핀을 끌어 위치를 조정하세요. <strong>방 안에 놓으면 그 공간으로 자동 배정</strong>되고, 핀을 클릭하면 이름을 수정할 수 있습니다.</div>
      </div>
      <div className="fp-surface">
        <FloorplanView
          data={floorplan}
          pins={pins}
          spaces={spaces}
          selectedSpaceId={null}
          selectedPinKey={selected?.key ?? null}
          onPinClick={(p) => setSelected(p)}
          onPinDragEnd={onPinDragEnd}
          pinRadius={0.3}
        />
      </div>
    </div>
  );
}
