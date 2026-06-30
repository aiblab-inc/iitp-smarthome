// 평면도 렌더 프리미티브 (frontend.md §13 · §11-6 웹=뷰 토글 / 월패드=풀). dumb: state in / intent out.
// 좌표 = 미터 viewBox + preserveAspectRatio → 웹 소형·월패드 대형 동일 코어가 컨테이너에 자동 스케일.
// 데이터(geometry/pins)·WS·인스턴스는 앱이 소유(§11-11). 앱이 device_placement+reg+store 로 pins 를 조립해 주입.
import React, { useRef, useState } from 'react';
import type { CartesianData, Room, Space } from './types';
import { getDeviceRoomId } from './utils';
import { DeviceIcon } from './DeviceIcon';

// 평면도 핀 = 좌표(미터)에 배치된 기기. 앱이 device_placement(x/y)+reg(label/type)+store(on) 로 조립.
export interface FloorplanPin {
  key: string;             // 고유 키 (예 `${node_id}:${ep}`)
  node_id: string;
  ep: number;
  x: number;               // meters
  y: number;               // meters
  type: string;            // 아이콘 canon 키 (앱이 device_type→canon 해석)
  label?: string;
  on?: boolean | null;     // true=켜짐 · false=꺼짐 · null/undefined=알수없음/판독전용
  unassigned?: boolean;    // true=어느 공간에도 미배정(space_id 없음) → 상태색 대신 경고색(앰버)으로 표시
}

export interface FloorplanViewProps {
  data: CartesianData;                                  // 기하(rooms 에 space_id)
  pins?: FloorplanPin[];
  spaces?: Space[];                                     // room.space_id → 이름 해석
  selectedSpaceId?: string | null;
  selectedPinKey?: string | null;                       // 강조할 핀(편집 시 선택 표시)
  onRoomClick?: (spaceId: string, roomId: string) => void;
  onPinClick?: (pin: FloorplanPin) => void;
  /** 제공 시 핀이 드래그 가능(편집 모드). 드롭 시 최종 미터 좌표(캔버스 내 clamp). 미제공=read-only. */
  onPinDragEnd?: (pin: FloorplanPin, x: number, y: number) => void;
  pinRadius?: number;                                   // 핀 반경(m, 미터-공간). 단말별 조정(웹 소형/월패드 대형). 기본 0.34
  className?: string;
  style?: React.CSSProperties;
}

// 색 토큰 — 프리미티브 자족(앱 CSS 변수에 미결합). 미터 단위 상수도 한 곳에.
const C = {
  wall: '#cbd5e1',
  roomStroke: 'rgba(110,168,254,0.35)',
  roomStrokeSel: '#6ea8fe',
  roomFillBase: 'rgba(255,255,255,0.03)',
  roomFillOn: 'rgba(110,168,254,0.16)',   // 켜진 기기 있는 방 상태 틴트
  roomFillSel: 'rgba(110,168,254,0.10)',
  pinOn: '#6ea8fe',
  pinOff: '#5b6675',
  pinUnknown: '#7c8695',
  pinUnassigned: '#e8b04b',   // 공간 미배정 경고색(앰버) — on/off 상태색을 대체

  pinBg: '#0e1116',
  label: 'rgba(230,237,243,0.85)',
  roomLabel: 'rgba(230,237,243,0.55)',
};

function polyPoints(room: Room, points: CartesianData['points']) {
  return room.corners.map((pid) => points[pid]).filter(Boolean) as { x: number; y: number }[];
}

export function FloorplanView({
  data,
  pins = [],
  spaces = [],
  selectedSpaceId,
  selectedPinKey,
  onRoomClick,
  onPinClick,
  onPinDragEnd,
  pinRadius,
  className,
  style,
}: FloorplanViewProps) {
  const { width, height, points, walls = [], rooms = [] } = data;
  const PIN_R = pinRadius ?? 0.34;        // 핀 반경(m, 미터-공간)
  const ICON = PIN_R * 1.2;               // 아이콘 변(m)
  const LABEL_FS = PIN_R * 0.95;          // 핀 라벨 폰트(m)
  const LABEL_DY = PIN_R + 0.42;          // 라벨 y 오프셋(m)
  const spaceName = (sid?: string) => (sid ? spaces.find((s) => s.id === sid)?.name : undefined);
  const pinColor = (on?: boolean | null) => (on == null ? C.pinUnknown : on ? C.pinOn : C.pinOff);

  // ── 드래그(편집) 상태 — onPinDragEnd 제공 시에만 활성. read-only 경로는 영향 없음.
  const editable = !!onPinDragEnd;
  const svgRef = useRef<SVGSVGElement | null>(null);
  const dragKey = useRef<string | null>(null);
  const moved = useRef(false);
  const [dragPos, setDragPos] = useState<{ key: string; x: number; y: number } | null>(null);

  // 클라이언트 px → SVG 사용자 단위(미터). CTM inverse 라 preserveAspectRatio letterbox 무관하게 정확.
  const toMeters = (clientX: number, clientY: number) => {
    const svg = svgRef.current;
    const ctm = svg?.getScreenCTM();
    if (!svg || !ctm) return null;
    const p = new DOMPoint(clientX, clientY).matrixTransform(ctm.inverse());
    return { x: Math.min(Math.max(p.x, 0), width), y: Math.min(Math.max(p.y, 0), height) };
  };
  const pinDown = (e: React.PointerEvent, pin: FloorplanPin) => {
    if (!editable) return;
    (e.currentTarget as Element).setPointerCapture(e.pointerId);
    dragKey.current = pin.key;
    moved.current = false;
  };
  const pinMove = (e: React.PointerEvent, pin: FloorplanPin) => {
    if (dragKey.current !== pin.key) return;
    const m = toMeters(e.clientX, e.clientY);
    if (!m) return;
    moved.current = true;
    setDragPos({ key: pin.key, x: m.x, y: m.y });
  };
  const pinUp = (e: React.PointerEvent, pin: FloorplanPin) => {
    if (dragKey.current !== pin.key) return;
    (e.currentTarget as Element).releasePointerCapture(e.pointerId);
    const m = toMeters(e.clientX, e.clientY);
    dragKey.current = null;
    setDragPos(null);
    if (moved.current && m) onPinDragEnd?.(pin, m.x, m.y);
    else onPinClick?.(pin); // 이동 없으면 클릭으로 해석(인스펙터 선택)
  };

  // 켜진 기기 핀이 속한 방 id 집합 — 1회 계산(방 폴리곤 in-polygon, getDeviceRoomId 재사용).
  const onRoomIds = new Set<string>();
  for (const p of pins) {
    if (!p.on) continue;
    const rid = getDeviceRoomId(p.x, p.y, rooms, points);
    if (rid) onRoomIds.add(rid);
  }

  return (
    <svg
      ref={svgRef}
      className={className}
      style={style}
      viewBox={`0 0 ${width} ${height}`}
      preserveAspectRatio="xMidYMid meet"
      width="100%"
      height="100%"
    >
      {/* 방 폴리곤 (+ 상태 틴트 + 이름) */}
      {rooms.map((room) => {
        const poly = polyPoints(room, points);
        if (poly.length < 3) return null; // partial/미작성 방어(setup.tsx degenerate 가드 동형)
        const ptsStr = poly.map((p) => `${p.x},${p.y}`).join(' ');
        const xs = poly.map((p) => p.x);
        const ys = poly.map((p) => p.y);
        const cx = (Math.min(...xs) + Math.max(...xs)) / 2;
        const cy = (Math.min(...ys) + Math.max(...ys)) / 2;
        const selected = selectedSpaceId != null && room.space_id === selectedSpaceId;
        const fill = selected ? C.roomFillSel : onRoomIds.has(room.id) ? C.roomFillOn : C.roomFillBase;
        const name = spaceName(room.space_id) ?? room.name ?? '';
        return (
          <g
            key={room.id}
            style={{ cursor: onRoomClick && room.space_id ? 'pointer' : 'default' }}
            onClick={() => room.space_id && onRoomClick?.(room.space_id, room.id)}
          >
            <polygon
              points={ptsStr}
              fill={fill}
              stroke={selected ? C.roomStrokeSel : C.roomStroke}
              strokeWidth={selected ? 0.08 : 0.05}
              strokeLinejoin="round"
            />
            {name && (
              <text
                x={cx}
                y={cy}
                textAnchor="middle"
                dominantBaseline="middle"
                fontSize={0.45}
                fill={C.roomLabel}
                style={{ pointerEvents: 'none', fontWeight: 600 }}
              >
                {name}
              </text>
            )}
          </g>
        );
      })}

      {/* 벽 */}
      {walls.map((w) => {
        const a = points[w.from];
        const b = points[w.to];
        if (!a || !b) return null;
        return (
          <line
            key={w.id}
            x1={a.x}
            y1={a.y}
            x2={b.x}
            y2={b.y}
            stroke={C.wall}
            strokeWidth={Math.max(w.thickness ?? 0.1, 0.06)}
            strokeLinecap="round"
          />
        );
      })}

      {/* 기기 핀 (circle + 아이콘 + 라벨). 색=on/off 상태. */}
      {pins.map((p) => {
        const col = p.unassigned ? C.pinUnassigned : pinColor(p.on); // 미배정 = 상태색 대신 앰버(ring+아이콘)
        const sel = selectedPinKey != null && p.key === selectedPinKey;
        const dp = dragPos && dragPos.key === p.key ? dragPos : p; // 드래그 중이면 transient 위치
        const editProps = editable
          ? {
              onPointerDown: (e: React.PointerEvent) => pinDown(e, p),
              onPointerMove: (e: React.PointerEvent) => pinMove(e, p),
              onPointerUp: (e: React.PointerEvent) => pinUp(e, p),
            }
          : { onClick: () => onPinClick?.(p) };
        return (
          <g
            key={p.key}
            transform={`translate(${dp.x},${dp.y})`}
            style={{ cursor: editable ? 'grab' : onPinClick ? 'pointer' : 'default' }}
            {...editProps}
          >
            {sel && <circle r={PIN_R + 0.2} fill={C.roomFillOn} stroke={C.roomStrokeSel} strokeWidth={0.09} />}
            <circle r={PIN_R} fill={C.pinBg} stroke={sel ? C.roomStrokeSel : col} strokeWidth={sel ? 0.13 : 0.07} />
            {/* DeviceIcon 색은 style.color 로 직접 전달 — nested-SVG currentColor 상속 의존 회피. */}
            <g transform={`translate(${-ICON / 2},${-ICON / 2})`}>
              <DeviceIcon type={p.type} size={ICON} style={{ color: col }} />
            </g>
            {p.label && (
              <text
                x={0}
                y={LABEL_DY}
                textAnchor="middle"
                fontSize={LABEL_FS}
                fill={C.label}
                style={{ pointerEvents: 'none' }}
              >
                {p.label}
              </text>
            )}
          </g>
        );
      })}
    </svg>
  );
}
