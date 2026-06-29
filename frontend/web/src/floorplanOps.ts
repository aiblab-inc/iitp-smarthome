// 평면도 geometry 순수 변환 — setup 마법사 스텝4·admin 구조 편집(§11-10) 공유 로직(중복 제거).
// CartesianData in → CartesianData out(불변). 영속(POST/PUT spaces·PUT floorplan)은 각 host 가 담당.
import type { CartesianData } from '@omnihub/ui';
import { snapCoordinate } from '@omnihub/ui';

const WALL = { thickness: 0.15, height: 2.5 };

/** 방의 bbox 폭·높이(m). 없거나 점 부재 시 0. */
export function roomDimensions(data: CartesianData, roomId: string): { width: number; height: number } {
  const room = data.rooms.find((r) => r.id === roomId);
  if (!room) return { width: 0, height: 0 };
  const xs = room.corners.map((pid) => data.points[pid]?.x).filter((x): x is number => x !== undefined);
  const ys = room.corners.map((pid) => data.points[pid]?.y).filter((y): y is number => y !== undefined);
  if (!xs.length || !ys.length) return { width: 0, height: 0 };
  return { width: Math.max(...xs) - Math.min(...xs), height: Math.max(...ys) - Math.min(...ys) };
}

/** 캔버스 중앙에 2.5×2.5m 방(점4·벽4) 추가. roomId 반환(host 가 space 링크에 사용). */
export function addRoom(data: CartesianData, name: string): { data: CartesianData; roomId: string } {
  const id = `room-${Date.now()}`;
  const cx = snapCoordinate(data.width / 2 - 1.5);
  const cy = snapCoordinate(data.height / 2 - 1.5);
  const [p1, p2, p3, p4] = [`p-${id}-1`, `p-${id}-2`, `p-${id}-3`, `p-${id}-4`];
  const points = {
    ...data.points,
    [p1]: { x: cx, y: cy },
    [p2]: { x: cx + 2.5, y: cy },
    [p3]: { x: cx + 2.5, y: cy + 2.5 },
    [p4]: { x: cx, y: cy + 2.5 },
  };
  const walls = [
    ...data.walls,
    { id: `w-${id}-1`, from: p1, to: p2, ...WALL },
    { id: `w-${id}-2`, from: p2, to: p3, ...WALL },
    { id: `w-${id}-3`, from: p3, to: p4, ...WALL },
    { id: `w-${id}-4`, from: p4, to: p1, ...WALL },
  ];
  const room = { id, name, corners: [p1, p2, p3, p4] };
  return { data: { ...data, points, walls, rooms: [...data.rooms, room] }, roomId: id };
}

/** 방 이름 변경(in-memory room.name — 정본 spaces 는 host 가 별도 PUT). */
export function renameRoom(data: CartesianData, roomId: string, name: string): CartesianData {
  return { ...data, rooms: data.rooms.map((r) => (r.id === roomId ? { ...r, name } : r)) };
}

/** 방 제거 + 고아 점·dangling 벽 정리. */
export function deleteRoom(data: CartesianData, roomId: string): CartesianData {
  const rooms = data.rooms.filter((r) => r.id !== roomId);
  const active = new Set<string>();
  rooms.forEach((r) => r.corners.forEach((pid) => active.add(pid)));
  const points: CartesianData['points'] = {};
  for (const [pid, pt] of Object.entries(data.points)) if (active.has(pid)) points[pid] = pt;
  const walls = data.walls.filter((w) => points[w.from] && points[w.to]);
  return { ...data, points, walls, rooms };
}

/** 방 전체를 (dx,dy)m 평행이동 — 방의 모든 코너 점을 옮긴다(캔버스 밖으로는 안 나가게 delta clamp).
 *  방마다 점이 독립이므로(공유 안 함) 다른 방에 영향 없음. */
export function moveRoom(data: CartesianData, roomId: string, dx: number, dy: number): CartesianData {
  const room = data.rooms.find((r) => r.id === roomId);
  if (!room) return data;
  const xs = room.corners.map((pid) => data.points[pid]?.x).filter((x): x is number => x !== undefined);
  const ys = room.corners.map((pid) => data.points[pid]?.y).filter((y): y is number => y !== undefined);
  if (!xs.length || !ys.length) return data;
  // 방 bbox 가 캔버스를 벗어나지 않도록 delta 제한.
  dx = Math.max(-Math.min(...xs), Math.min(dx, data.width - Math.max(...xs)));
  dy = Math.max(-Math.min(...ys), Math.min(dy, data.height - Math.max(...ys)));
  if (dx === 0 && dy === 0) return data;
  const points = { ...data.points };
  for (const pid of room.corners) {
    const pt = points[pid];
    if (pt) points[pid] = { x: pt.x + dx, y: pt.y + dy };
  }
  return { ...data, points };
}

/** 방을 한 축(가로/세로) newValue(m)로 리사이즈 — min 모서리 고정, 비례 스케일(0.5m 스냅). */
export function resizeRoom(data: CartesianData, roomId: string, axis: 'width' | 'height', value: number): CartesianData {
  const room = data.rooms.find((r) => r.id === roomId);
  if (!room) return data;
  const xs = room.corners.map((pid) => data.points[pid]?.x).filter((x): x is number => x !== undefined);
  const ys = room.corners.map((pid) => data.points[pid]?.y).filter((y): y is number => y !== undefined);
  if (!xs.length || !ys.length) return data;
  const minX = Math.min(...xs);
  const minY = Math.min(...ys);
  const curW = Math.max(...xs) - minX;
  const curH = Math.max(...ys) - minY;
  const points = { ...data.points };
  room.corners.forEach((pid) => {
    const pt = points[pid];
    if (!pt) return;
    if (axis === 'width' && curW > 0 && pt.x > minX + 0.05) {
      points[pid] = { ...pt, x: snapCoordinate(minX + ((pt.x - minX) / curW) * value) };
    } else if (axis === 'height' && curH > 0 && pt.y > minY + 0.05) {
      points[pid] = { ...pt, y: snapCoordinate(minY + ((pt.y - minY) / curH) * value) };
    }
  });
  return { ...data, points };
}
