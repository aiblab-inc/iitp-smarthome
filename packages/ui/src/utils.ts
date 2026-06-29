import { Point, Room } from './types';

export const snapCoordinate = (v: number) => {
  return Math.round(v * 2) / 2;
};

export const isPointInPolygon = (x: number, y: number, polygon: Point[]) => {
  let inside = false;
  for (let i = 0, j = polygon.length - 1; i < polygon.length; j = i++) {
    const xi = polygon[i].x, yi = polygon[i].y;
    const xj = polygon[j].x, yj = polygon[j].y;
    
    const intersect = ((yi > y) !== (yj > y))
        && (x < (xj - xi) * (y - yi) / (yj - yi) + xi);
    if (intersect) inside = !inside;
  }
  return inside;
};

export const getDeviceRoomId = (x: number, y: number, rooms: Room[], points: { [id: string]: Point }) => {
  for (const room of rooms) {
    const polyPoints = room.corners.map(pid => points[pid]).filter(Boolean);
    if (polyPoints.length >= 3 && isPointInPolygon(x, y, polyPoints)) {
      return room.id;
    }
  }
  return null;
};
