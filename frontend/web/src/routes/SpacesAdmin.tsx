// 공간·기기 통합 오서링(§11-10 M3+M4 통합, 2026-06-29) — 3-모드(기기 배치 | 목록 | 평면도 편집).
// 데이터/op·API 분리 보존(화면 레벨 통합). 핀 배치부터 구현 — 나머지는 후속 placeholder.
import { useEffect, useMemo, useRef, useState } from 'react';
import { NavLink, useParams } from 'react-router-dom';
import { useDeviceStore, FloorplanView, deviceTypeToIcon, deviceTypeToKo, getDeviceRoomId, type CartesianData, type FloorplanPin, type Room } from '@omnihub/ui';
import { apiGet, apiPost, apiPut, apiDelete } from '../api';
import { useWS } from '../WSContext';
import type { AssignedDevice } from '../components/DeviceCard';
import { FloorplanEditor } from '../components/FloorplanEditor';
import { addRoom, renameRoom, deleteRoom, resizeRoom, moveRoom } from '../floorplanOps';
import { useToasts, ToastRail } from '../components/toast';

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

// 우선순위·빈도순: 핀 배치(주 작업·기본) > 목록(보조·평면도 불요) > 구조 편집(setup-time·드묾, 디엠퍼사이즈).
const MODES: { seg: string; label: string; rare?: boolean }[] = [
  { seg: '', label: '기기 배치' },
  { seg: 'list', label: '목록' },
  { seg: 'structure', label: '평면도 편집', rare: true },
];

export function SpacesAdmin() {
  const { mode } = useParams<{ mode?: string }>();
  const active = mode ?? '';

  return (
    <div className="admin-screen">
      <div className="admin-head">
        <h2>공간·기기</h2>
        <div className="view-toggle">
          {MODES.map((m) => (
            <NavLink
              key={m.seg}
              to={`/admin/spaces${m.seg ? `/${m.seg}` : ''}`}
              end
              className={({ isActive }) => `${isActive ? 'active' : ''}${m.rare ? ' rare' : ''}`}
            >
              {m.label}
            </NavLink>
          ))}
        </div>
      </div>
      {active === 'list' ? <ListMode /> : active === 'structure' ? <StructureMode /> : <PinPlacement />}
    </div>
  );
}

// 목록 모드(M3·M4) — 공간 list CRUD + 기기 배정/라벨/공간변경/삭제. 평면도 불요.
function ListMode() {
  const [spaces, setSpaces] = useState<Space[]>([]);
  const [devices, setDevices] = useState<AssignedDevice[]>([]);
  const [unassigned, setUnassigned] = useState<AssignedDevice[]>([]);
  const [newSpace, setNewSpace] = useState('');
  const { toasts, push } = useToasts();

  const loadSpaces = () => apiGet<Space[]>('/api/spaces').then((s) => setSpaces(s ?? [])).catch(() => {});
  const loadDevices = () =>
    apiGet<{ assigned: AssignedDevice[]; unassigned: UnassignedItem[] }>('/api/devices')
      .then((d) => { setDevices(d.assigned ?? []); setUnassigned((d.unassigned ?? []).map(unassignedToCard)); })
      .catch(() => {});
  useEffect(() => { loadSpaces(); loadDevices(); }, []);

  const countIn = (spaceId: string) => devices.filter((d) => d.space_id === spaceId).length;
  const epPut = (d: AssignedDevice, body: Record<string, unknown>) => apiPut(`/api/devices/${d.node_id}/${d.endpoint_id}`, body);

  // ── 공간
  const addSpace = () => {
    const name = newSpace.trim();
    if (!name) return;
    apiPost('/api/spaces', { name }).then(() => { setNewSpace(''); loadSpaces(); push('info', `'${name}' 추가됨`); }).catch(() => push('err', '공간 추가 실패'));
  };
  const renameSpace = (id: string, name: string) => {
    setSpaces((p) => p.map((s) => (s.id === id ? { ...s, name } : s)));
    apiPut(`/api/spaces/${id}`, { name }).catch(() => { push('err', '이름 저장 실패'); loadSpaces(); });
  };
  const deleteSpace = (s: Space) => {
    // G1 가드(§13-6): 배정 기기가 있으면 백엔드가 409로 거부 → 먼저 재배정 안내(선차단).
    const n = countIn(s.id);
    if (n) { push('err', `이 공간에 배정된 기기 ${n}개를 먼저 다른 공간으로 옮긴 뒤 삭제하세요.`); return; }
    if (!window.confirm(`'${s.name}' 공간을 삭제할까요?`)) return;
    apiDelete(`/api/spaces/${s.id}`)
      .then(() => { loadSpaces(); push('info', '공간 삭제됨'); })
      .catch((e) => { const x = String(e); push('err', x.includes('409') ? '배정 기기가 있어 삭제 불가' : x.includes('403') ? '보안 확인 취소됨' : '삭제 실패'); });
  };

  // ── 기기
  const setLabel = (d: AssignedDevice, label: string) => {
    setDevices((p) => p.map((x) => (x.node_id === d.node_id && x.endpoint_id === d.endpoint_id ? { ...x, label } : x)));
    if (label.trim()) epPut(d, { label: label.trim() }).catch(() => { push('err', '이름 저장 실패'); loadDevices(); });
  };
  const setSpace = (d: AssignedDevice, space_id: string) => {
    setDevices((p) => p.map((x) => (x.node_id === d.node_id && x.endpoint_id === d.endpoint_id ? { ...x, space_id } : x)));
    epPut(d, { space_id }).then(() => push('info', '공간 변경됨')).catch(() => { push('err', '공간 변경 실패'); loadDevices(); });
  };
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
        <div className="list-section-head"><h3>공간 {spaces.length}</h3></div>
        <div className="list-add">
          <input className="fp-editor-input" value={newSpace} onChange={(e) => setNewSpace(e.target.value)} placeholder="새 공간 이름…" onKeyDown={(e) => e.key === 'Enter' && addSpace()} />
          <button className="fp-editor-addbtn" onClick={addSpace}>＋ 추가</button>
        </div>
        {spaces.map((s) => (
          <div key={s.id} className="list-row">
            <input className="fp-editor-input list-grow" defaultValue={s.name} onBlur={(e) => e.target.value.trim() && e.target.value !== s.name && renameSpace(s.id, e.target.value.trim())} />
            <span className="list-dim">{countIn(s.id)} 기기</span>
            <button className="btn-danger-sm" onClick={() => deleteSpace(s)}>삭제</button>
          </div>
        ))}
      </section>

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
        {unassigned.length > 0 && <div className="list-subhead">미할당 (커미셔닝됨 — 이름·공간 부여)</div>}
        {unassigned.map((u) => <AssignRow key={`${u.node_id}:${u.endpoint_id}`} card={u} spaces={spaces} onAssign={assign} />)}
      </section>
      <ToastRail toasts={toasts} fixed />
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

const EMPTY_CANVAS = (): CartesianData => ({ width: 12, height: 8, points: {}, walls: [], rooms: [], doors: [], devices: [] });

// 구조 편집 — FloorplanEditor + 공유 ops + per-op 영속. 방 그리기=공간 생성(POST space + PUT floorplan),
// 이름변경=PUT space, 삭제=DELETE space(G1 409), 리사이즈=PUT floorplan(디바운스). hydration=GET floorplan + space_id→이름.
function StructureMode() {
  const [data, setData] = useState<CartesianData | null>(null);
  const [spaces, setSpaces] = useState<Space[]>([]);
  const [selectedRoomId, setSelectedRoomId] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  const dataRef = useRef<CartesianData | null>(null);
  const resizeTimer = useRef<ReturnType<typeof setTimeout> | null>(null);

  const set = (d: CartesianData) => { dataRef.current = d; setData(d); };
  const flash = (m: string) => { setErr(m); setTimeout(() => setErr(null), 4000); };
  const loadSpaces = () => apiGet<Space[]>('/api/spaces').then((s) => setSpaces(s ?? [])).catch(() => {});

  useEffect(() => {
    loadSpaces();
    apiGet<{ data: CartesianData }>('/api/floorplan').then((r) => set(r.data)).catch(() => set(EMPTY_CANVAS()));
  }, []);

  const resolveName = (room: Room) =>
    (room.space_id ? spaces.find((s) => s.id === room.space_id)?.name : undefined) ?? room.name ?? '';

  // 평면도 doc 저장 — 이름 제외(정본=spaces, §13-1), rooms 는 {id,space_id,corners}.
  const putFloorplan = (d: CartesianData) =>
    apiPut('/api/floorplan', {
      width: d.width, height: d.height, points: d.points, walls: d.walls, doors: d.doors ?? [],
      rooms: d.rooms.map((r) => ({ id: r.id, space_id: r.space_id ?? '', corners: r.corners })),
    });

  const handleAdd = async (name: string) => {
    const d = dataRef.current;
    if (!d || busy) return;
    setBusy(true);
    try {
      const res = await apiPost<{ id?: string; space_id?: string }>('/api/spaces', { name });
      const spaceId = res.id || res.space_id || '';
      const { data: d2, roomId } = addRoom(d, name);
      const d3 = { ...d2, rooms: d2.rooms.map((r) => (r.id === roomId ? { ...r, space_id: spaceId } : r)) };
      await putFloorplan(d3);
      set(d3); setSelectedRoomId(roomId); loadSpaces();
    } catch { flash('방 추가 실패'); } finally { setBusy(false); }
  };

  const handleRename = (roomId: string, name: string) => {
    const d = dataRef.current;
    if (!d) return;
    const room = d.rooms.find((r) => r.id === roomId);
    set(renameRoom(d, roomId, name)); // 로컬 즉시(표시)
    if (room?.space_id) {
      setSpaces((prev) => prev.map((s) => (s.id === room.space_id ? { ...s, name } : s))); // 낙관
      apiPut(`/api/spaces/${room.space_id}`, { name }).catch(() => { flash('이름 저장 실패'); loadSpaces(); });
    }
  };

  const handleDelete = async (roomId: string) => {
    const d = dataRef.current;
    if (!d || busy) return;
    const room = d.rooms.find((r) => r.id === roomId);
    setBusy(true);
    try {
      if (room?.space_id) await apiDelete(`/api/spaces/${room.space_id}`); // 배정 기기 있으면 409
      const d2 = deleteRoom(d, roomId);
      await putFloorplan(d2);
      set(d2); if (selectedRoomId === roomId) setSelectedRoomId(null); loadSpaces();
    } catch (e) {
      const s = String(e);
      flash(
        s.includes('409') ? '이 공간에 배정된 기기가 있어 삭제 불가 — 목록에서 먼저 재배정하세요'
          : s.includes('403') ? '보안 확인이 취소되어 삭제하지 못했습니다(공간 삭제는 본인 확인 필요).'
            : '삭제 실패'
      );
    } finally { setBusy(false); }
  };

  const persistGeometryDebounced = (d2: CartesianData, failMsg: string) => {
    if (resizeTimer.current) clearTimeout(resizeTimer.current);
    resizeTimer.current = setTimeout(() => { putFloorplan(d2).catch(() => flash(failMsg)); }, 500);
  };
  const handleResize = (roomId: string, axis: 'width' | 'height', value: number) => {
    const d = dataRef.current;
    if (!d) return;
    const d2 = resizeRoom(d, roomId, axis, value);
    set(d2); // 로컬 즉시
    persistGeometryDebounced(d2, '크기 저장 실패'); // 슬라이더 디바운스
  };
  const handleMove = (roomId: string, dx: number, dy: number) => {
    const d = dataRef.current;
    if (!d) return;
    set(moveRoom(d, roomId, dx, dy)); // 드래그 증분 즉시 반영
  };
  const handleMoveEnd = () => {
    if (dataRef.current) persistGeometryDebounced(dataRef.current, '위치 저장 실패');
  };

  if (!data) return <div className="admin-body"><p className="admin-note">불러오는 중…</p></div>;

  return (
    <div className="structure-layout">
      <FloorplanEditor
        data={data}
        selectedRoomId={selectedRoomId}
        onSelectRoom={setSelectedRoomId}
        onAddRoom={handleAdd}
        onRenameRoom={handleRename}
        onDeleteRoom={handleDelete}
        onResizeRoom={handleResize}
        onMoveRoom={handleMove}
        onMoveEnd={handleMoveEnd}
        resolveName={resolveName}
        busy={busy}
      />
      {err && <div className="device-error">{err}</div>}
    </div>
  );
}

// 핀 배치 — 기존 도면 backdrop(geometry 잠금) + 기기 핀 드래그(x/y만, space_id 불변). placement=시각 오버레이.
function PinPlacement() {
  const ws = useWS();
  const states = useDeviceStore(ws.store);
  const [floorplan, setFloorplan] = useState<CartesianData | null>(null);
  const [placements, setPlacements] = useState<Placement[]>([]);
  const [devices, setDevices] = useState<AssignedDevice[]>([]);
  const [unregistered, setUnregistered] = useState<AssignedDevice[]>([]);
  const [spaces, setSpaces] = useState<Space[]>([]);
  const [selected, setSelected] = useState<FloorplanPin | null>(null);
  const [labelDraft, setLabelDraft] = useState('');
  // 토스트 스택 — 오버레이(absolute)라 도면을 리사이즈하지 않고, 여러 개를 한 번에 쌓아 표현.
  const [toasts, setToasts] = useState<{ id: number; type: 'err' | 'info'; text: string }[]>([]);
  const toastSeq = useRef(0);
  const pushToast = (type: 'err' | 'info', text: string) => {
    const id = ++toastSeq.current;
    setToasts((prev) => [...prev, { id, type, text }]);
    setTimeout(() => setToasts((prev) => prev.filter((t) => t.id !== id)), type === 'err' ? 4000 : 2500);
  };

  const loadFloorplan = () =>
    apiGet<{ data: CartesianData }>('/api/floorplan').then((r) => setFloorplan(r.data)).catch(() => setFloorplan(null));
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

  if (!floorplan) {
    return (
      <div className="admin-body admin-empty-cta">
        <p className="admin-note">평면도가 아직 없습니다. 평면도를 작성하면 기기를 도면 위에 배치할 수 있습니다.</p>
        <NavLink className="btn-cta" to="/admin/spaces/structure">평면도 작성하기 →</NavLink>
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
          selectedSpaceId={null}
          selectedPinKey={selected?.key ?? null}
          onPinClick={(p) => setSelected(p)}
          onPinDragEnd={onPinDragEnd}
          pinRadius={0.3}
        />
      </div>
      <div className="toast-rail">
        {toasts.map((t) => (
          <div key={t.id} className={`toast ${t.type}`}>{t.text}</div>
        ))}
      </div>
    </div>
  );
}
