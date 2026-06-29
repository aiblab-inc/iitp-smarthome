import './style.css';

// ── Types ─────────────────────────────────────────────────────────────────────

interface WSChatResponse {
  req_id?: string;
  token?: string;
  done?: boolean;
  error?: string;
}

interface WSPushEvent {
  type: string;          // e.g. "attribute_changed"
  node_id?: string;
  ep?: number;
  cl?: number;
  attribute?: string;
  value?: unknown;
  ts?: string;
  [key: string]: unknown;
}

type WSMessage = WSChatResponse | WSPushEvent;

function isPushEvent(msg: WSMessage): msg is WSPushEvent {
  return typeof (msg as WSPushEvent).type === 'string';
}

interface CardMeta {
  id: number;
  timestamp: Date;
  correlationId: string;
  sessionId: string;
  payload: { message: string; session_id: string };
}

// ── State ─────────────────────────────────────────────────────────────────────

const GATEWAY_WS = (import.meta.env.VITE_GATEWAY_WS as string | undefined) ?? 'ws://localhost:8080/ws';

let ws: WebSocket | null = null;
let correlationId = crypto.randomUUID();
let cardCount = 0;
let activeCardId: number | null = null;
let cardStartTime = 0;

// ── DOM refs ──────────────────────────────────────────────────────────────────

const statusEl       = document.getElementById('status')!;
const corrIdEl       = document.getElementById('corr-id')!;
const regenBtn       = document.getElementById('regen-btn')!;
const msgInput       = document.getElementById('msg-input') as HTMLTextAreaElement;
const sessInput      = document.getElementById('sess-input') as HTMLInputElement;
const sendBtn        = document.getElementById('send-btn') as HTMLButtonElement;
const historyEl      = document.getElementById('history')!;
const eventsEl       = document.getElementById('events')!;
const clearEventsBtn = document.getElementById('clear-events-btn')!;
const clearHistBtn   = document.getElementById('clear-history-btn')!;
const simEventBtn    = document.getElementById('sim-event-btn')!;

corrIdEl.textContent = correlationId;

// ── WebSocket ─────────────────────────────────────────────────────────────────

function connect() {
  if (ws) return;
  ws = new WebSocket(GATEWAY_WS);

  ws.onopen = () => setStatus('connected', '● CONNECTED');

  ws.onclose = () => {
    setStatus('disconnected', '○ DISCONNECTED');
    ws = null;
    if (activeCardId !== null) finalizeCard(activeCardId, 'WebSocket 연결 끊김');
    setTimeout(connect, 3000);
  };

  ws.onerror = () => setStatus('error', '✕ ERROR');

  ws.onmessage = (e: MessageEvent) => {
    const msg: WSMessage = JSON.parse(e.data as string);

    if (isPushEvent(msg)) {
      appendEvent(msg);
      return;
    }

    // Chat stream response
    if (activeCardId === null) return;
    if (msg.error) {
      appendToken(activeCardId, msg.error);
      finalizeCard(activeCardId, msg.error);
      return;
    }
    if (msg.token) appendToken(activeCardId, msg.token);
    if (msg.done)  finalizeCard(activeCardId, null);
  };
}

function setStatus(cls: string, text: string) {
  statusEl.className = cls;
  statusEl.textContent = text;
}

// ── Send ──────────────────────────────────────────────────────────────────────

function send() {
  const message = msgInput.value.trim();
  if (!message) return;
  if (!ws || ws.readyState !== WebSocket.OPEN) {
    alert('Gateway에 연결되어 있지 않습니다.');
    return;
  }

  const sessionId = sessInput.value.trim() || `sess-${Date.now()}`;
  const payload = { message, session_id: sessionId };

  cardCount++;
  activeCardId = cardCount;
  cardStartTime = Date.now();
  sendBtn.disabled = true;

  createCard({ id: cardCount, timestamp: new Date(), correlationId, sessionId, payload });
  ws.send(JSON.stringify(payload));
}

sendBtn.addEventListener('click', send);
msgInput.addEventListener('keydown', (e) => { if (e.key === 'Enter' && e.ctrlKey) send(); });

// ── Presets ───────────────────────────────────────────────────────────────────

document.querySelectorAll<HTMLButtonElement>('[data-preset]').forEach(btn => {
  btn.addEventListener('click', () => { msgInput.value = btn.dataset.preset ?? ''; msgInput.focus(); });
});

regenBtn.addEventListener('click', () => {
  correlationId = crypto.randomUUID();
  corrIdEl.textContent = correlationId;
});

clearEventsBtn.addEventListener('click', () => { eventsEl.innerHTML = ''; });
clearHistBtn.addEventListener('click',   () => { historyEl.innerHTML = ''; });

// ── Simulate push event ───────────────────────────────────────────────────────

simEventBtn.addEventListener('click', () => {
  const fake: WSPushEvent = {
    type: 'attribute_changed',
    node_id: 'node-0001',
    ep: 1,
    cl: 6,
    attribute: 'onOff',
    value: Math.random() > 0.5,
    ts: new Date().toISOString(),
  };
  appendEvent(fake);
});

// ── Events panel ──────────────────────────────────────────────────────────────

function appendEvent(event: WSPushEvent) {
  const ts = event.ts ? new Date(event.ts) : new Date();
  const timeStr = ts.toLocaleTimeString('ko-KR', {
    hour12: false, hour: '2-digit', minute: '2-digit', second: '2-digit',
  }) + '.' + String(ts.getMilliseconds()).padStart(3, '0');

  const card = document.createElement('div');
  card.className = 'event-card';

  if (event.type === 'attribute_changed') {
    card.innerHTML = `
      <div class="event-header">
        <span class="event-time">${timeStr}</span>
        <span class="event-type">${event.type}</span>
      </div>
      <div class="event-body">
        <div class="event-line">
          <span class="event-key">node</span>
          <span class="event-val">${event.node_id ?? '—'}</span>
        </div>
        <div class="event-line">
          <span class="event-key">ep / cl</span>
          <span class="event-val">${event.ep ?? '—'} / ${event.cl ?? '—'}</span>
        </div>
        <div class="event-line">
          <span class="event-key">attribute</span>
          <span class="event-val accent">${event.attribute ?? '—'}</span>
        </div>
        <div class="event-line">
          <span class="event-key">value</span>
          <span class="event-val value">${JSON.stringify(event.value)}</span>
        </div>
      </div>
    `;
  } else {
    // Generic fallback for unknown event types
    card.innerHTML = `
      <div class="event-header">
        <span class="event-time">${timeStr}</span>
        <span class="event-type">${event.type}</span>
      </div>
      <pre class="event-raw">${JSON.stringify(event, null, 2)}</pre>
    `;
  }

  eventsEl.insertBefore(card, eventsEl.firstChild);
}

// ── History cards ─────────────────────────────────────────────────────────────

function createCard(meta: CardMeta) {
  const timeStr = meta.timestamp.toLocaleTimeString('ko-KR', {
    hour12: false, hour: '2-digit', minute: '2-digit', second: '2-digit',
  }) + '.' + String(meta.timestamp.getMilliseconds()).padStart(3, '0');

  const card = document.createElement('div');
  card.className = 'card';
  card.id = `card-${meta.id}`;
  card.innerHTML = `
    <div class="card-header">
      <span class="card-num">#${meta.id}</span>
      <span class="card-time">${timeStr}</span>
      <span class="card-endpoint">WS /ws</span>
      <span class="card-badge pending" id="card-${meta.id}-badge">● PENDING</span>
    </div>
    <div class="card-body">
      <div class="section-label">▶ REQUEST</div>
      <div class="code-block">
        <div class="hdr-line">
          <span class="hdr-key">X-Correlation-Id</span>
          <span class="hdr-val corr">${meta.correlationId}</span>
        </div>
        <div class="hdr-line">
          <span class="hdr-key">session_id</span>
          <span class="hdr-val">${meta.sessionId}</span>
        </div>
        <pre class="json-body">${JSON.stringify(meta.payload, null, 2)}</pre>
      </div>
      <div class="section-label">◀ RESPONSE</div>
      <div class="response-stream" id="card-${meta.id}-stream"></div>
    </div>
  `;
  historyEl.insertBefore(card, historyEl.firstChild);
}

function appendToken(id: number, token: string) {
  const stream = document.getElementById(`card-${id}-stream`);
  if (!stream) return;
  const span = document.createElement('span');
  span.className = 'token';
  span.textContent = token;
  stream.appendChild(span);
}

function finalizeCard(id: number, error: string | null) {
  const elapsed = Date.now() - cardStartTime;
  const badge = document.getElementById(`card-${id}-badge`);
  const card  = document.getElementById(`card-${id}`);
  if (!badge || !card) return;

  if (error) {
    badge.textContent = '✕ ERROR';
    badge.className = 'card-badge error';
    card.classList.add('card-error');
  } else {
    badge.textContent = `✓ DONE  ${elapsed}ms`;
    badge.className = 'card-badge done';
  }

  activeCardId = null;
  sendBtn.disabled = false;
}

// ── Boot ──────────────────────────────────────────────────────────────────────

connect();
