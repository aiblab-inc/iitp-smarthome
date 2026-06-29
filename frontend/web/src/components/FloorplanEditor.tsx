// 평면도 구조 에디터(프레젠테이션) — setup 스텝4·admin 구조 편집(§11-10) 공유.
// state in(data) / intent out(add/rename/delete/resize/select). 영속·상태는 host 소유. 테마=CSS 변수 자동 적응.
import { useRef, useState } from 'react';
import type { CartesianData, Room } from '@omnihub/ui';
import { roomDimensions } from '../floorplanOps';

export interface FloorplanEditorProps {
  data: CartesianData;
  selectedRoomId: string | null;
  onSelectRoom: (id: string | null) => void;
  onAddRoom: (name: string) => void;
  onRenameRoom: (roomId: string, name: string) => void;
  onDeleteRoom: (roomId: string) => void;
  onResizeRoom: (roomId: string, axis: 'width' | 'height', value: number) => void;
  onMoveRoom?: (roomId: string, dx: number, dy: number) => void;  // 증분 평행이동(m). 제공 시 방 드래그 가능.
  onMoveEnd?: () => void;                                          // 드래그 종료(영속 트리거).
  resolveName?: (room: Room) => string;   // 표시 이름(setup=room.name / admin=space 이름). 기본 room.name.
  busy?: boolean;
}

export function FloorplanEditor({
  data,
  selectedRoomId,
  onSelectRoom,
  onAddRoom,
  onRenameRoom,
  onDeleteRoom,
  onResizeRoom,
  onMoveRoom,
  onMoveEnd,
  resolveName,
  busy,
}: FloorplanEditorProps) {
  const [newName, setNewName] = useState('');
  const nameOf = (r: Room) => resolveName?.(r) ?? r.name ?? '';
  const dim = selectedRoomId ? roomDimensions(data, selectedRoomId) : { width: 0, height: 0 };
  const selected = data.rooms.find((r) => r.id === selectedRoomId) || null;

  const add = () => { onAddRoom(newName.trim() || `새 공간 ${data.rooms.length + 1}`); setNewName(''); };

  // ── 방 드래그-이동(onMoveRoom 제공 시). 증분 delta 를 host 가 적용. 이동 없으면 클릭=선택.
  const svgRef = useRef<SVGSVGElement | null>(null);
  const dragRoom = useRef<string | null>(null);
  const lastPt = useRef<{ x: number; y: number } | null>(null);
  const movedRef = useRef(false);
  const movable = !!onMoveRoom && !busy;
  const toMeters = (clientX: number, clientY: number) => {
    const ctm = svgRef.current?.getScreenCTM();
    if (!ctm) return null;
    const p = new DOMPoint(clientX, clientY).matrixTransform(ctm.inverse());
    return { x: p.x, y: p.y };
  };
  const roomDown = (e: React.PointerEvent, roomId: string) => {
    if (!movable) { onSelectRoom(roomId); return; }
    (e.currentTarget as Element).setPointerCapture(e.pointerId);
    dragRoom.current = roomId;
    lastPt.current = toMeters(e.clientX, e.clientY);
    movedRef.current = false;
  };
  const roomMove = (e: React.PointerEvent, roomId: string) => {
    if (dragRoom.current !== roomId || !lastPt.current) return;
    const cur = toMeters(e.clientX, e.clientY);
    if (!cur) return;
    const dx = cur.x - lastPt.current.x;
    const dy = cur.y - lastPt.current.y;
    if (dx === 0 && dy === 0) return;
    movedRef.current = true;
    lastPt.current = cur;
    onMoveRoom?.(roomId, dx, dy);
  };
  const roomUp = (e: React.PointerEvent, roomId: string) => {
    if (dragRoom.current !== roomId) return;
    (e.currentTarget as Element).releasePointerCapture(e.pointerId);
    dragRoom.current = null;
    lastPt.current = null;
    if (movedRef.current) onMoveEnd?.();
    else onSelectRoom(roomId);
  };

  return (
    <div className="fp-editor">
      <div className="fp-editor-controls">
        <div className="fp-editor-add">
          <input
            className="fp-editor-input"
            value={newName}
            onChange={(e) => setNewName(e.target.value)}
            placeholder="새 방 이름…"
            onKeyDown={(e) => e.key === 'Enter' && add()}
            disabled={busy}
          />
          <button className="fp-editor-addbtn" onClick={add} disabled={busy}>＋</button>
        </div>

        <div className="fp-editor-roomlist">
          {data.rooms.length === 0 && <div className="admin-note">방을 추가해 평면도를 시작하세요.</div>}
          {data.rooms.map((room) => (
            <div
              key={room.id}
              className={`fp-editor-room${selectedRoomId === room.id ? ' active' : ''}`}
              onClick={() => onSelectRoom(room.id)}
            >
              <input
                className="fp-editor-roomname"
                value={nameOf(room)}
                onChange={(e) => onRenameRoom(room.id, e.target.value)}
                onClick={(e) => e.stopPropagation()}
                disabled={busy}
              />
              <button
                className="fp-editor-del"
                title="공간 삭제"
                onClick={(e) => { e.stopPropagation(); onDeleteRoom(room.id); }}
                disabled={busy}
              >🗑</button>
            </div>
          ))}
        </div>

        {selected && (
          <div className="fp-editor-resize">
            <div className="fp-editor-resize-title">📐 {nameOf(selected)} 크기</div>
            {(['width', 'height'] as const).map((axis) => (
              <div key={axis} className="fp-editor-slider">
                <div className="fp-editor-slider-head">
                  <span>{axis === 'width' ? '가로' : '세로'}</span>
                  <span className="fp-editor-slider-val">{(axis === 'width' ? dim.width : dim.height).toFixed(1)}m</span>
                </div>
                <input
                  type="range" min="1.5" max="8.0" step="0.5"
                  value={axis === 'width' ? dim.width : dim.height}
                  onChange={(e) => onResizeRoom(selected.id, axis, parseFloat(e.target.value))}
                  disabled={busy}
                />
              </div>
            ))}
          </div>
        )}
      </div>

      <div className="fp-editor-canvas">
        <svg ref={svgRef} viewBox={`0 0 ${data.width} ${data.height}`} preserveAspectRatio="xMidYMid meet" width="100%" height="100%">
          {data.walls.map((w) => {
            const a = data.points[w.from], b = data.points[w.to];
            if (!a || !b) return null;
            return <line key={w.id} x1={a.x} y1={a.y} x2={b.x} y2={b.y}
              stroke="#cbd5e1" strokeWidth={Math.max(w.thickness ?? 0.1, 0.06)} strokeLinecap="round" />;
          })}
          {data.rooms.map((room) => {
            const poly = room.corners.map((pid) => data.points[pid]).filter(Boolean) as { x: number; y: number }[];
            if (poly.length < 3) return null;
            const xs = poly.map((p) => p.x), ys = poly.map((p) => p.y);
            const cx = (Math.min(...xs) + Math.max(...xs)) / 2, cy = (Math.min(...ys) + Math.max(...ys)) / 2;
            const sel = selectedRoomId === room.id;
            return (
              <g
                key={room.id}
                style={{ cursor: movable ? 'grab' : 'pointer' }}
                onPointerDown={(e) => roomDown(e, room.id)}
                onPointerMove={(e) => roomMove(e, room.id)}
                onPointerUp={(e) => roomUp(e, room.id)}
              >
                <polygon
                  points={poly.map((p) => `${p.x},${p.y}`).join(' ')}
                  fill={sel ? 'rgba(110,168,254,0.18)' : 'rgba(110,168,254,0.06)'}
                  stroke={sel ? 'var(--accent, #6ea8fe)' : 'rgba(110,168,254,0.4)'}
                  strokeWidth={sel ? 0.1 : 0.06}
                  strokeLinejoin="round"
                />
                <text x={cx} y={cy} textAnchor="middle" dominantBaseline="middle" fontSize={0.45}
                  fill="rgba(230,237,243,0.7)" style={{ pointerEvents: 'none', fontWeight: 600 }}>{nameOf(room)}</text>
              </g>
            );
          })}
        </svg>
      </div>
    </div>
  );
}
