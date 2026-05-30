export interface Space {
  id: string;
  name: string;
}

export interface Device {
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
}

export type WSIncoming = WSDeviceStateMsg | WSChatMsg;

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
}
