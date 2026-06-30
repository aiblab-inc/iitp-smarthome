export interface Space {
  id: string;
  name: string;
}

export interface Device {
  id: string;
  name: string;
  type: string;      // e.g. 'bulb', 'speaker', 'lock', etc.
  x: number;         // in meters
  y: number;         // in meters
  state: boolean | string; // on/off, unlocked/locked, sensor values, etc.
  space_id?: string;
}

export interface LegacyDevice {
  node_id: string;
  endpoint_id: number;
  label: string;
  space_id: string;
}

// "node_id:ep:attribute" → value
export type DeviceStateMap = Record<string, boolean | number | null>;

export interface WSDeviceStateMsg {
  type: 'device_state';
  ts: string;
  node_id: string;
  ep: number;
  cl: number;
  attribute: string;
  value: boolean | number | null;
}

export interface WSChatMsg {
  req_id?: string;
  token?: string;
  done?: boolean;
  error?: string;
  // 인라인 액션 카드 ref(frontend.md §11-6 ④) — done 프레임에서만 동봉. Gateway WS chat passthrough.
  device_refs?: { node_id: string; ep: number }[];
  suggestions?: { id: string; text: string }[];
}

// chat 스트림에 인라인되는 액션 카드(§11-6 ④). 데이터만 — 렌더(스토어 배선)는 소비 앱이 renderCards 로 소유.
export type InlineCard =
  | { kind: 'device'; node_id: string; ep: number }
  | { kind: 'suggestion'; id: string; text: string };

// 평면도 live-bound 신호(frontend.md §13-6) — gateway FloorplanChangedMsg 와 와이어 정합.
// signal-only: 수신 클라가 GET /api/floorplan 으로 geometry 를 refetch 한다.
export interface WSFloorplanChangedMsg {
  type: 'floorplan_changed';
  scope: 'geometry' | 'placement';
  version?: number;          // geometry: 새 floorplan version
  node_id?: string;          // placement: 대상 node
  action?: 'save' | 'delete' | 'set' | 'remove';
}

export type WSIncoming = WSDeviceStateMsg | WSFloorplanChangedMsg | WSChatMsg;

export interface AutomationRule {
  rule_id: string;
  name: string;
  trigger_events: string;
  action: string;
  enabled: boolean;
  source: string;
  created_at: string;
  updated_at: string;
}

export interface ChatEntry {
  id: string;
  role: 'user' | 'assistant';
  content: string;
  pending?: boolean;
  // 이 메시지에 인라인되는 액션 카드(§11-6 ④). ChatLog 가 텍스트 직후 renderCards 로 렌더(앱 소유 배선).
  cards?: InlineCard[];
}

export interface Point {
  x: number;
  y: number;
}

export interface Wall {
  id: string;
  from: string;
  to: string;
  thickness: number; // in meters (e.g., 0.15)
  height: number;    // in meters (e.g., 2.5)
}

export interface Room {
  id: string;
  name?: string;       // 편집기 in-memory 전용. 런타임 doc 은 이름 미저장(정본=spaces, §13-1) → 옵셔널.
  space_id?: string;   // 런타임 doc 의 방↔공간 링크(저장 시 매핑). 렌더 시 spaces 에서 이름 해석.
  corners: string[];   // Point IDs
}

export interface Door {
  id: string;
  name: string;
  type: 'swing' | 'sliding';
  x: number;         // in meters (anchor point)
  y: number;         // in meters (anchor point)
  angle: number;     // in degrees (orientation)
  width: number;     // in meters (e.g., 0.9)
}

export interface CartesianData {
  width: number;     // canvas size in meters (e.g. 15)
  height: number;    // canvas size in meters (e.g. 15)
  points: { [id: string]: Point };
  walls: Wall[];
  rooms: Room[];
  devices: Device[];
  doors?: Door[];
}
