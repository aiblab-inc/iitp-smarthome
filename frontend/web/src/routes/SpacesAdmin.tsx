// 공간·평면도 구조 오서링(§11-10 M3, admin:* — 2026-06-30 기기 배정/배치는 /devices(resident) 분리).
// 2-모드(공간 목록 | 평면도 편집). 공간 CRUD + 방 작도만 — 기기 배정/배치/삭제는 /devices.
import { useEffect, useRef, useState } from 'react';
import { NavLink, useParams } from 'react-router-dom';
import { type CartesianData, type Room } from '@omnihub/ui';
import { apiGet, apiPost, apiPut, apiDelete } from '../api';
import { FloorplanEditor } from '../components/FloorplanEditor';
import { addRoom, renameRoom, deleteRoom, resizeRoom, moveRoom } from '../floorplanOps';
import { useToasts } from '../components/toast';

interface Space { id: string; name: string; }

// 우선순위·빈도순: 공간 목록(주 작업·기본) > 평면도 편집(setup-time·드묾, 디엠퍼사이즈).
const MODES: { seg: string; label: string; rare?: boolean }[] = [
  { seg: '', label: '목록' },
  { seg: 'structure', label: '평면도 편집', rare: true },
];

export function SpacesAdmin() {
  const { mode } = useParams<{ mode?: string }>();
  const active = mode ?? '';

  return (
    <div className="admin-screen">
      <div className="admin-head">
        <h2>공간</h2>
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
      {active === 'structure' ? <StructureMode /> : <SpaceList />}
    </div>
  );
}

// 공간 목록(M3) — 공간 list CRUD(생성·이름변경·삭제). 평면도 불요. 기기 배정은 /devices.
function SpaceList() {
  const [spaces, setSpaces] = useState<Space[]>([]);
  const [counts, setCounts] = useState<Record<string, number>>({}); // space_id → 배정 기기 수(삭제 G1 선차단용)
  const [newSpace, setNewSpace] = useState('');
  const { push } = useToasts();

  const loadSpaces = () => apiGet<Space[]>('/api/spaces').then((s) => setSpaces(s ?? [])).catch(() => {});
  // 기기 수는 삭제 G1 가드(배정 기기 있으면 409) 선차단 안내용으로만 집계.
  const loadCounts = () =>
    apiGet<{ assigned: { space_id: string }[] }>('/api/devices')
      .then((d) => {
        const c: Record<string, number> = {};
        for (const dev of d.assigned ?? []) if (dev.space_id) c[dev.space_id] = (c[dev.space_id] ?? 0) + 1;
        setCounts(c);
      })
      .catch(() => {});
  useEffect(() => { loadSpaces(); loadCounts(); }, []);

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
    const n = counts[s.id] ?? 0;
    if (n) { push('err', `이 공간에 배정된 기기 ${n}개를 먼저 다른 공간으로 옮긴 뒤 삭제하세요(기기 탭).`); return; }
    if (!window.confirm(`'${s.name}' 공간을 삭제할까요?`)) return;
    apiDelete(`/api/spaces/${s.id}`)
      .then(() => { loadSpaces(); push('info', '공간 삭제됨'); })
      .catch((e) => { const x = String(e); push('err', x.includes('409') ? '배정 기기가 있어 삭제 불가' : x.includes('403') ? '보안 확인 취소됨' : '삭제 실패'); });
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
            <span className="list-dim">{counts[s.id] ?? 0} 기기</span>
            <button className="btn-danger-sm" onClick={() => deleteSpace(s)}>삭제</button>
          </div>
        ))}
        {spaces.length === 0 && <div className="admin-note">공간이 없습니다. 위에서 추가하거나 평면도 편집에서 방을 그리세요.</div>}
      </section>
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
  const { push } = useToasts();
  const dataRef = useRef<CartesianData | null>(null);
  const resizeTimer = useRef<ReturnType<typeof setTimeout> | null>(null);

  const set = (d: CartesianData) => { dataRef.current = d; setData(d); };
  const flash = (m: string) => push('err', m); // 전역 토스트 레인(§11-7)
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
        s.includes('409') ? '이 공간에 배정된 기기가 있어 삭제 불가 — 기기 탭에서 먼저 재배정하세요'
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
    </div>
  );
}
