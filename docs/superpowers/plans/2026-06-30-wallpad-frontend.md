# 월패드 프론트엔드 구현 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 세대 거치 공용 월패드 앱(3종 #1)을 확정 설계(`design/frontend.md §2·§3·§4·§9-A`)대로 구현한다 — 제어 풀 캔버스(상시·무PIN baseline) + chat 호출 드로어(이름+PIN 위임·일시).

**Architecture:** 먼저 `@omnihub/ui`에 공유 위젯·chat 프리미티브·WS 라우팅 코어를 추출(2026-06-30 §2 정합 정정 B·C·D — 웹도 이를 소비하도록 마이그레이션)한 뒤, 월패드 앱을 그 공유 자산 위에 짓는다. 월패드는 **2개의 WebSocket을 동시 운용**한다: ① device-baseline WS(in-band client 토큰, 상시·무PIN 보기/제어) ② chat user WS(PIN 위임 OTT, 호출형·일시). 현재 `frontend/wallpad/src`는 확정 설계 이전의 prototype이라 **전량 폐기·재작성**한다.

**Tech Stack:** Vite 8 + React 19 + Vanilla CSS · `@omnihub/ui`(소스-직접 워크스페이스, `main=./src/index.ts`) · 인증=aib-auth `client_credentials`(브라우저 SDK 아님) · gateway REST `/api/*` + WS `/ws`.

## Global Constraints

- **버전 핀:** 모든 패키지 `0.0.0-dev` 고정. React `^19.2.6` · TypeScript `^5.4.0` · Vite `^8.0.14`(web·기존 wallpad와 동일).
- **테스트 사이클 = `tsc`(noEmit 타입체크) + `vite build` + dev 런타임 확인.** 이 모노레포 프런트엔드(web·wallpad·`@omnihub/ui`)에는 **단위 테스트 러너가 설정돼 있지 않다**(vitest/jest/MSW 부재 — 확인됨). 웹 전체가 `검증=tsc·vite build·dev 런타임`으로 검수됐다(`frontend.md` Stage 1·2 노트). 본 플랜은 그 established 패턴을 따른다 — 신규 테스트 하니스 도입은 범위 밖(웹 검증 방식과의 정합·미요청 스코프 확대 회피). 각 Task는 typecheck+build로 게이트한다.
- **로깅:** 브라우저 콘솔 직접 사용 금지 규격은 백엔드(Go/Py/matter) 대상. 프런트는 web과 동일하게 `console.error`(연결 실패 등)만 최소 사용(web `WSContext`/`api.ts` 선례).
- **공유 우선(중복금지 캐논):** 기기 카드·chat·WS 라우팅은 `@omnihub/ui`에서 소비한다. 월패드 전용 컴포넌트를 새로 만들기 전에 공유 추출(Phase 0)을 먼저 끝낸다.
- **단말 정체:** 월패드 = 고정 가로 ≥1024px 키오스크. 스마트폰 리플로우(`@media` 1열) **미적용**(§2-2). `base: '/wallpad/'`로 빌드(web 컨테이너가 `/wallpad/`에 호스팅 — `svc-gateway.md` line 67).
- **critical·admin 구조적 제외(불변식 §9-A):** 월패드엔 관리·프로필·확장·자동화 편집 surface가 **없다**. 미할당 기기는 **정보성 배지만**(액션 없음).
- **토큰 부트스트랩 = Gateway 네트워크-게이트 브로커(확정 2026-06-30, `auth.md §2.1`):** 월패드 브라우저는 `client_secret`을 **갖지 않는다**. Gateway 키리스 라우트 **`GET /api/wallpad/bootstrap-token`**(신뢰 네트워크 게이트)이 secret을 서버측 env(`WALLPAD_S2S_SECRET`)로 보유한 채 `client_credentials` 교환을 대행하고 **client JWT만** 브라우저에 반환한다. 반환 토큰은 진짜 `wallpad-s2s` client JWT라 이후 REST/WS 검증 경로는 무변경(D26 #2·#3). 게이트 = Gateway가 `WALLPAD_BOOTSTRAP_TRUSTED_CIDR`(env)로 호출자 IP 검사(미스→403). per-device 자격 미도입(단일 `wallpad-s2s` 신원 모델 보존). → **Task 4가 백엔드 라우트 + 프런트 부트스트랩을 함께 구현**한다.

---

## File Structure

**Phase 0 — `@omnihub/ui` 공유 추출(web도 소비 전환):**
- Create `packages/ui/src/DeviceCardView.tsx` — controlled 기기 카드(state in / intent out) + canon ko 네이밍. (web `DeviceCard.tsx`의 렌더 로직 이관 + `deviceCanon` 네이밍 추가.)
- Create `packages/ui/src/chat.tsx` — controlled chat 프리미티브(`ChatLog`·`ChatComposer`).
- Create `packages/ui/src/wsRouter.ts` — auth-주입형 WS 메시지 라우팅 코어(`createWSRouter`: 핸드셰이크 콜백 + onChat/onFloorplan/onExtensions 레지스트리 + `device_state→store`).
- Modify `packages/ui/src/index.ts` — 신규 3종 export.
- Modify `frontend/web/src/components/DeviceCard.tsx`·`ChatPane.tsx`·`WSContext.tsx` — 공유분 소비로 전환(중복 제거, 동작 동일).

**Phase 1 — 월패드 셸·인증·device WS:**
- Modify `services/gateway/main.go`(+ `frontend/wallpad` 백엔드) — 신규 키리스 브로커 라우트 `GET /api/wallpad/bootstrap-token`(네트워크 게이트 + 서버측 client_credentials 대행).
- Modify `frontend/wallpad/vite.config.ts`·`tsconfig.json` — base·proxy.
- Create `frontend/wallpad/src/wallpadAuth.ts` — 브로커에서 client 토큰 부트스트랩 + REST 헬퍼.
- Create `frontend/wallpad/src/wallpadWS.ts` — device-baseline WS(공유 라우터 + client-토큰 핸드셰이크·silent 재인증).
- Rewrite `frontend/wallpad/src/app.tsx` — 셸(헤더 + 제어 캔버스 + 드로어 마운트). 기존 prototype 폐기.
- Create `frontend/wallpad/src/components/Header.tsx`.

**Phase 2 — 제어 풀 캔버스:**
- Create `frontend/wallpad/src/components/ControlCanvas.tsx` — 공간 탭 + 기기 카드 그리드(공유 카드 소비·낙관 제어).

**Phase 3 — chat 호출 드로어 + PIN 위임:**
- Create `frontend/wallpad/src/chatSession.ts` — chat-auth → OTT → user WS 생명주기·상태머신.
- Create `frontend/wallpad/src/components/ChatDrawer.tsx` — 이름 피커 + PIN 패드 + 드로어(공유 chat 프리미티브).
- Modify `frontend/wallpad/src/app.tsx` — 드로어 배선·제안 카드.
- Create `frontend/wallpad/src/app.css` — 풀 캔버스·드로어 슬라이드·키오스크 고정 레이아웃(Vanilla CSS).

---

## Phase 0 — `@omnihub/ui` 공유 추출

> 이 Phase가 끝나면 web은 동작이 동일한 채로 공유분을 소비한다(중복 제거). 월패드는 이 공유 위에 짓는다.

### Task 1: `DeviceCardView` 공유 추출 + canon ko 네이밍

**Files:**
- Create: `packages/ui/src/DeviceCardView.tsx`
- Modify: `packages/ui/src/index.ts`
- Modify: `frontend/web/src/components/DeviceCard.tsx`

**Interfaces:**
- Consumes: `DeviceStateMap`(types.ts), `deviceCanon`(`deviceCanon.ts` — 기존 `deviceTypeToIcon`과 동거; canon ko 조회 함수 확인/추가).
- Produces:
  ```ts
  export interface DeviceCardModel {
    node_id: string; endpoint_id: number; label: string; space_id: string; device_type: number;
  }
  export function DeviceCardView(props: {
    device: DeviceCardModel;
    states: DeviceStateMap;
    onToggle: (d: DeviceCardModel, on: boolean) => void;
  }): JSX.Element;
  // 표시명 우선순위(§5): device.label → canon ko(device_type) → en → node_id.
  export function deviceDisplayName(device: DeviceCardModel): string;
  ```

- [ ] **Step 1: canon ko 조회 함수 확인.** `packages/ui/src/deviceCanon.ts`를 읽어 `device_type → {en,ko}` 조회가 있는지 본다. 없으면 추가:

```ts
// packages/ui/src/deviceCanon.ts 에 추가(기존 deviceTypeToIcon 옆).
// canon JSON(packages/device-canon/device-types.json)은 deviceCanon 이 이미 로드. 없으면 동일 import 사용.
export function deviceTypeToKo(deviceType: number): string | null {
  const entry = CANON[deviceType]; // 기존 deviceCanon 의 canon 맵 변수명에 맞춰 조정
  return entry?.ko ?? null;
}
export function deviceTypeToEn(deviceType: number): string | null {
  const entry = CANON[deviceType];
  return entry?.en ?? null;
}
```

- [ ] **Step 2: `DeviceCardView.tsx` 작성** — web `DeviceCard.tsx`의 readout 로직을 그대로 이관하되, **표시명에 canon ko 폴백을 추가**(D 정정). web 카드는 `label || node_id`였음.

```tsx
// packages/ui/src/DeviceCardView.tsx
// 공유 기기 카드(§5·§8) — controlled: state in / intent out. 표시명 = label → canon ko → en → node_id.
import type { DeviceStateMap } from './types';
import { deviceTypeToKo, deviceTypeToEn } from './deviceCanon';

export interface DeviceCardModel {
  node_id: string; endpoint_id: number; label: string; space_id: string; device_type: number;
}

export function deviceDisplayName(d: DeviceCardModel): string {
  return d.label || deviceTypeToKo(d.device_type) || deviceTypeToEn(d.device_type) || d.node_id;
}

const AIR_QUALITY = ['알수없음', '좋음', '보통', '약간나쁨', '나쁨', '매우나쁨', '위험'];
const SYSTEM_MODE: Record<number, string> = { 0: '꺼짐', 1: '자동', 3: '냉방', 4: '난방', 5: '예비난방', 7: '송풍' };
const OP_STATE: Record<number, string> = { 0: '정지', 1: '동작중', 2: '일시정지', 3: '오류' };
const VALVE_STATE: Record<number, string> = { 0: '닫힘', 1: '열림', 2: '전환중' };

export function DeviceCardView({
  device, states, onToggle,
}: {
  device: DeviceCardModel;
  states: DeviceStateMap;
  onToggle: (d: DeviceCardModel, on: boolean) => void;
}) {
  const n = device.node_id;
  const ep = device.endpoint_id;
  const g = (cl: number, attr: string) => states[`${n}:${ep}:${cl}:${attr}`];
  const has = (cl: number, attr: string) => `${n}:${ep}:${cl}:${attr}` in states;
  const num = (v: unknown): number | null => (typeof v === 'number' ? v : null);

  const controllable = has(6, 'onOff');
  const isOn = Boolean(g(6, 'onOff'));
  const level = num(g(8, 'currentLevel'));
  const brightnessPct = level != null ? Math.round((level / 254) * 100) : null;

  const readouts: { label: string; value: string }[] = [];
  const t = num(g(1026, 'measuredValue'));
  if (t != null) readouts.push({ label: '온도', value: `${(t / 100).toFixed(1)}°C` });
  const h = num(g(1029, 'measuredValue'));
  if (h != null) readouts.push({ label: '습도', value: `${Math.round(h / 100)}%` });
  const lt = num(g(513, 'localTemperature'));
  if (lt != null) readouts.push({ label: '현재', value: `${(lt / 100).toFixed(1)}°C` });
  const mode = num(g(513, 'systemMode'));
  if (mode != null) readouts.push({ label: '모드', value: SYSTEM_MODE[mode] ?? String(mode) });
  const setC = num(g(513, 'occupiedCoolingSetpoint'));
  const setH = num(g(513, 'occupiedHeatingSetpoint'));
  const setp = setC ?? setH;
  if (setp != null) readouts.push({ label: '설정', value: `${(setp / 100).toFixed(1)}°C` });
  const lock = g(257, 'lockState');
  if (lock != null) readouts.push({ label: '잠금', value: lock === 1 ? '잠김' : lock === 2 ? '해제' : '미잠금' });
  const pos = num(g(258, 'currentPositionLiftPercent100ths'));
  if (pos != null) readouts.push({ label: '내림', value: `${Math.round(pos / 100)}%` });
  const occ = g(1030, 'occupancy');
  if (occ != null) readouts.push({ label: '재실', value: Number(occ) & 1 ? '있음' : '없음' });
  const contact = g(69, 'stateValue');
  if (contact != null) readouts.push({ label: '접점', value: contact ? '감지' : '해제' });
  const aq = num(g(91, 'airQuality'));
  if (aq != null) readouts.push({ label: '공기질', value: AIR_QUALITY[aq] ?? String(aq) });
  const valve = num(g(129, 'currentState'));
  if (valve != null) readouts.push({ label: '밸브', value: VALVE_STATE[valve] ?? String(valve) });
  const op = num(g(96, 'operationalState'));
  if (op != null) readouts.push({ label: '동작', value: OP_STATE[op] ?? String(op) });
  const power = num(g(144, 'activePower'));
  if (power != null && controllable) readouts.push({ label: '전력', value: `${Math.round(power / 1000)}W` });

  const known = controllable || readouts.length > 0;
  const name = deviceDisplayName(device);

  return (
    <div className={`dev-card${controllable && isOn ? ' on' : ''}${!known ? ' unknown' : ''}`} title={`${n} · ep${ep}`}>
      <div className="dev-card-top">
        <span className="dev-label">{name}</span>
        {controllable ? (
          <button className={`dev-toggle${isOn ? ' on' : ''}`} onClick={() => onToggle(device, !isOn)} title={isOn ? '끄기' : '켜기'}>
            {isOn ? '켜짐' : '꺼짐'}
          </button>
        ) : (
          <span className="dev-tag">센서</span>
        )}
      </div>
      {controllable && brightnessPct != null && (
        <div className="dev-readout">
          <span className="dev-readout-label">밝기</span>
          <div className="dev-level"><div className="dev-level-bar" style={{ width: `${brightnessPct}%` }} /></div>
          <span className="dev-readout-val">{brightnessPct}%</span>
        </div>
      )}
      {readouts.map((r) => (
        <div className="dev-readout" key={r.label}>
          <span className="dev-readout-label">{r.label}</span>
          <span className="dev-readout-val">{r.value}</span>
        </div>
      ))}
      {!known && <div className="dev-meta">상태 정보 없음</div>}
    </div>
  );
}
```

- [ ] **Step 3: `index.ts` export 추가**

```ts
// packages/ui/src/index.ts 에 추가
export * from './DeviceCardView';
```

- [ ] **Step 4: web `DeviceCard.tsx`를 공유 소비로 전환** — 로컬 렌더 로직을 삭제하고 re-export 어댑터로 축소(web `DevicePane`은 `AssignedDevice`·`DeviceCard`를 import 중이라 이름을 보존).

```tsx
// frontend/web/src/components/DeviceCard.tsx (전체 교체)
// 공유 DeviceCardView 소비(2026-06-30 §2-B 추출). web 로컬 타입명/컴포넌트명 보존 어댑터.
import { DeviceCardView, type DeviceCardModel } from '@omnihub/ui';
export type AssignedDevice = DeviceCardModel;
export const DeviceCard = DeviceCardView;
```

- [ ] **Step 5: 타입체크 + 빌드 검증**

Run: `cd frontend/web && npx tsc --noEmit && npx vite build`
Expected: PASS(에러 0). web DevicePane이 `DeviceCard`/`AssignedDevice`를 그대로 import해 렌더 동일.

- [ ] **Step 6: 커밋**

```bash
cd /Users/wempi/Documents/nextomnihome
git add packages/ui/src/DeviceCardView.tsx packages/ui/src/deviceCanon.ts packages/ui/src/index.ts frontend/web/src/components/DeviceCard.tsx
git commit -F - <<'EOF'
feat(ui): DeviceCardView 공유 추출 + canon ko 네이밍 (월패드 선행, §2-B/D)

웹 DeviceCard 렌더 로직을 @omnihub/ui 로 승격하고 표시명에 canon ko
폴백(label→canon ko→en→node_id)을 추가(웹은 label||node_id 였음, §5/D 정정).
웹은 어댑터로 공유분 소비 — 동작 불변. 월패드가 두 번째 소비자.

Co-Authored-By: Claude Opus 4.8 (1M context) <noreply@anthropic.com>
EOF
```

---

### Task 2: chat 프리미티브 공유 추출

**Files:**
- Create: `packages/ui/src/chat.tsx`
- Modify: `packages/ui/src/index.ts`
- Modify: `frontend/web/src/components/ChatPane.tsx`

**Interfaces:**
- Consumes: `ChatEntry`(types.ts).
- Produces:
  ```ts
  export function ChatLog(props: { entries: ChatEntry[]; emptyHint?: string }): JSX.Element;
  export function ChatComposer(props: {
    disabled?: boolean; placeholder?: string; onSend: (text: string) => void;
  }): JSX.Element;
  ```

- [ ] **Step 1: `chat.tsx` 작성** — web `ChatPane`의 스트림 렌더 + sticky 스크롤 + 입력창을 controlled 프리미티브로 분리(상태는 소비 앱이 소유).

```tsx
// packages/ui/src/chat.tsx
// 공유 chat 프리미티브(§3·§11-11) — controlled. 메시지 상태/WS 는 소비 앱이 소유, 여기선 표시·입력만.
import { useEffect, useRef, useState } from 'react';
import type { ChatEntry } from './types';

export function ChatLog({ entries, emptyHint }: { entries: ChatEntry[]; emptyHint?: string }) {
  const ref = useRef<HTMLDivElement>(null);
  const stick = useRef(true);
  const onScroll = () => {
    const el = ref.current;
    if (el) stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < 80;
  };
  useEffect(() => {
    if (stick.current) ref.current?.scrollTo(0, ref.current.scrollHeight);
  }, [entries]);
  return (
    <div className="chat-stream" ref={ref} onScroll={onScroll}>
      {entries.length === 0 && emptyHint && <div className="chat-hint">{emptyHint}</div>}
      {entries.map((e) => (
        <div key={e.id} className={`chat-bubble ${e.role}`}>
          {e.content || (e.pending ? <span className="chat-typing">…</span> : '')}
        </div>
      ))}
    </div>
  );
}

export function ChatComposer({
  disabled, placeholder, onSend,
}: {
  disabled?: boolean; placeholder?: string; onSend: (text: string) => void;
}) {
  const [input, setInput] = useState('');
  const submit = (e: React.FormEvent) => {
    e.preventDefault();
    const msg = input.trim();
    if (!msg || disabled) return;
    onSend(msg);
    setInput('');
  };
  return (
    <form className="chat-input" onSubmit={submit}>
      <input value={input} onChange={(ev) => setInput(ev.target.value)} placeholder={placeholder} disabled={disabled} />
      <button type="submit" disabled={disabled || !input.trim()}>보내기</button>
    </form>
  );
}
```

- [ ] **Step 2: `index.ts` export 추가**

```ts
export * from './chat';
```

- [ ] **Step 3: web `ChatPane.tsx`를 공유 소비로 전환** — WS·entries 상태 소유는 유지, 표시/입력만 공유분 사용.

```tsx
// frontend/web/src/components/ChatPane.tsx (전체 교체)
// 좌측 chat 스파인(§11-6). 상태·WS 는 여기 소유, 표시/입력은 @omnihub/ui 공유 프리미티브(§2-B 추출).
import { useEffect, useRef, useState } from 'react';
import { ChatLog, ChatComposer, type ChatEntry, type WSChatMsg } from '@omnihub/ui';
import { useWS } from '../WSContext';

const SESSION_ID = `web-${crypto.randomUUID()}`;

export function ChatPane() {
  const ws = useWS();
  const [entries, setEntries] = useState<ChatEntry[]>([]);
  const [busy, setBusy] = useState(false);
  const pendingId = useRef<string | null>(null);

  useEffect(() => {
    return ws.onChat((msg: WSChatMsg) => {
      const id = pendingId.current;
      if (!id) return;
      if (msg.error) {
        setEntries((p) => p.map((e) => (e.id === id ? { ...e, content: msg.error!, pending: false } : e)));
        setBusy(false); pendingId.current = null; return;
      }
      if (msg.token) setEntries((p) => p.map((e) => (e.id === id ? { ...e, content: e.content + msg.token } : e)));
      if (msg.done) { setEntries((p) => p.map((e) => (e.id === id ? { ...e, pending: false } : e))); setBusy(false); pendingId.current = null; }
    });
  }, [ws]);

  const send = (text: string) => {
    const uid = `u-${Date.now()}`;
    const aid = `a-${Date.now()}`;
    setEntries((p) => [...p, { id: uid, role: 'user', content: text }, { id: aid, role: 'assistant', content: '', pending: true }]);
    pendingId.current = aid;
    setBusy(true);
    ws.sendChat(text, SESSION_ID);
  };

  return (
    <div className="chat-pane">
      <div className="pane-head"><span className="pane-title">대화</span></div>
      <ChatLog entries={entries} emptyHint='무엇이든 물어보거나 명령해 보세요. 예) "거실 불 켜줘"' />
      <ChatComposer disabled={!ws.connected || busy} placeholder={ws.connected ? '메시지 입력…' : '연결 중…'} onSend={send} />
    </div>
  );
}
```

- [ ] **Step 4: 타입체크 + 빌드**

Run: `cd frontend/web && npx tsc --noEmit && npx vite build`
Expected: PASS. (CSS 클래스 `chat-stream`·`chat-bubble`·`chat-input` 등은 web `app.css`에 기존 존재 — 변동 없음.)

- [ ] **Step 5: 커밋**

```bash
cd /Users/wempi/Documents/nextomnihome
git add packages/ui/src/chat.tsx packages/ui/src/index.ts frontend/web/src/components/ChatPane.tsx
git commit -F - <<'EOF'
feat(ui): chat 프리미티브(ChatLog/ChatComposer) 공유 추출 (§2-B)

웹 ChatPane 의 스트림 렌더·sticky 스크롤·입력창을 controlled 공유분으로
분리. WS·메시지 상태는 소비 앱 소유 유지. 월패드 드로어가 재사용.

Co-Authored-By: Claude Opus 4.8 (1M context) <noreply@anthropic.com>
EOF
```

---

### Task 3: WS 라우팅 코어 공유 추출(auth-주입형)

**Files:**
- Create: `packages/ui/src/wsRouter.ts`
- Modify: `packages/ui/src/index.ts`
- Modify: `frontend/web/src/WSContext.tsx`

**Interfaces:**
- Consumes: `DeviceStore`(deviceStore.ts), `WSChatMsg`·`WSFloorplanChangedMsg`(types.ts).
- Produces:
  ```ts
  export interface WSExtensionsChangedMsg { type: 'extensions_changed'; name: string; removed?: boolean; extension?: unknown }
  export interface WSRouterOpts {
    url: string;
    store: DeviceStore;
    /** 연결 오픈 직후 1회. 반환 문자열(들)을 {type:auth,token} 으로 전송. throw 시 닫고 재연결. */
    authenticate: (ws: WebSocket) => Promise<void>;
    onConnectedChange?: (connected: boolean) => void;
    reauthMs?: number;            // 주기 재인증 간격(없으면 미실행)
    onReauth?: (ws: WebSocket) => Promise<void>;
  }
  export interface WSRouter {
    sendChat: (message: string, sessionId: string) => void;
    sendControl: (p: { node_id: string; ep: number; cl: number; command: string; value?: Record<string, unknown> }) => void;
    onChat: (h: (m: WSChatMsg) => void) => () => void;
    onFloorplan: (h: (m: WSFloorplanChangedMsg) => void) => () => void;
    onExtensions: (h: (m: WSExtensionsChangedMsg) => void) => () => void;
    close: () => void;
  }
  export function createWSRouter(opts: WSRouterOpts): WSRouter;
  ```
- **설계 근거:** auth 부트스트랩(OTT 발급 출처)이 클라마다 다르므로(web=browser SDK·월패드=client토큰/`/api/wallpad/chat-auth`) **콜백 주입**으로 분리한다(§2-C). 메시지 라우팅(`device_state→store`·핸들러 레지스트리)·재연결만 공유.

- [ ] **Step 1: `wsRouter.ts` 작성** — web `WSContext`의 소켓 생명주기·메시지 분배를 auth 주입형으로 일반화.

```ts
// packages/ui/src/wsRouter.ts
// 공유 WS 라우팅 코어(§3·§2-C) — auth 부트스트랩 주입형. 메시지 분배·device_state→store·재연결만 공유.
import type { DeviceStore } from './deviceStore';
import type { WSChatMsg, WSFloorplanChangedMsg } from './types';

export interface WSExtensionsChangedMsg { type: 'extensions_changed'; name: string; removed?: boolean; extension?: unknown }

export interface WSRouterOpts {
  url: string;
  store: DeviceStore;
  authenticate: (ws: WebSocket) => Promise<void>;
  onConnectedChange?: (connected: boolean) => void;
  reauthMs?: number;
  onReauth?: (ws: WebSocket) => Promise<void>;
}

export interface WSRouter {
  sendChat: (message: string, sessionId: string) => void;
  sendControl: (p: { node_id: string; ep: number; cl: number; command: string; value?: Record<string, unknown> }) => void;
  onChat: (h: (m: WSChatMsg) => void) => () => void;
  onFloorplan: (h: (m: WSFloorplanChangedMsg) => void) => () => void;
  onExtensions: (h: (m: WSExtensionsChangedMsg) => void) => () => void;
  close: () => void;
}

export function createWSRouter(opts: WSRouterOpts): WSRouter {
  const chatHandlers = new Set<(m: WSChatMsg) => void>();
  const floorplanHandlers = new Set<(m: WSFloorplanChangedMsg) => void>();
  const extensionsHandlers = new Set<(m: WSExtensionsChangedMsg) => void>();
  let ws: WebSocket | null = null;
  let cancelled = false;
  let reauthTimer: ReturnType<typeof setInterval> | null = null;

  const connect = () => {
    if (cancelled) return;
    const sock = new WebSocket(opts.url);
    ws = sock;
    sock.onopen = async () => {
      try {
        await opts.authenticate(sock);
        if (sock.readyState === WebSocket.OPEN) sock.send(JSON.stringify({ type: 'sync' }));
        opts.onConnectedChange?.(true);
        if (opts.reauthMs && opts.onReauth) {
          reauthTimer = setInterval(() => { opts.onReauth!(sock).catch(() => {}); }, opts.reauthMs);
        }
      } catch {
        sock.close();
      }
    };
    sock.onclose = () => {
      opts.onConnectedChange?.(false);
      if (reauthTimer) { clearInterval(reauthTimer); reauthTimer = null; }
      if (!cancelled) setTimeout(connect, 3000);
    };
    sock.onerror = () => sock.close();
    sock.onmessage = (e: MessageEvent) => {
      let msg: any;
      try { msg = JSON.parse(e.data as string); } catch { return; }
      if (msg.type === 'device_state') {
        opts.store.applyServer(msg.node_id, msg.ep, msg.cl, msg.attribute, msg.value);
      } else if (msg.type === 'floorplan_changed') {
        floorplanHandlers.forEach((h) => h(msg as WSFloorplanChangedMsg));
      } else if (msg.type === 'extensions_changed') {
        extensionsHandlers.forEach((h) => h(msg as WSExtensionsChangedMsg));
      } else {
        chatHandlers.forEach((h) => h(msg as WSChatMsg));
      }
    };
  };
  connect();

  const send = (payload: object) => {
    if (ws?.readyState === WebSocket.OPEN) ws.send(JSON.stringify(payload));
  };
  return {
    sendChat: (message, sessionId) => send({ type: 'chat', message, session_id: sessionId }),
    sendControl: (p) => send({ type: 'control', value: {}, ...p }),
    onChat: (h) => { chatHandlers.add(h); return () => chatHandlers.delete(h); },
    onFloorplan: (h) => { floorplanHandlers.add(h); return () => floorplanHandlers.delete(h); },
    onExtensions: (h) => { extensionsHandlers.add(h); return () => extensionsHandlers.delete(h); },
    close: () => { cancelled = true; if (reauthTimer) clearInterval(reauthTimer); ws?.close(); },
  };
}
```

- [ ] **Step 2: `index.ts` export 추가**

```ts
export * from './wsRouter';
```

- [ ] **Step 3: web `WSContext.tsx`를 라우터 코어 소비로 전환** — auth 부트스트랩(browser SDK OTT)만 web에 남기고 라우팅은 공유. 외부 API(`useWS`·`WSApi`)는 불변(소비처 무변경).

```tsx
// frontend/web/src/WSContext.tsx (전체 교체)
// 셸 단일 /ws 소유(§11-7). auth=browser SDK OTT(web 전용), 라우팅=@omnihub/ui createWSRouter(§2-C 공유).
import { createContext, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { createDeviceStore, createWSRouter, type DeviceStore, type WSChatMsg, type WSFloorplanChangedMsg, type WSExtensionsChangedMsg, type WSRouter } from '@omnihub/ui';
import { authClient } from './auth';

export interface WSApi {
  store: DeviceStore;
  connected: boolean;
  sendChat: (message: string, sessionId: string) => void;
  sendControl: (p: { node_id: string; ep: number; cl: number; command: string; value?: Record<string, unknown> }) => void;
  onChat: (h: (m: WSChatMsg) => void) => () => void;
  onFloorplan: (h: (m: WSFloorplanChangedMsg) => void) => () => void;
  onExtensions: (h: (m: WSExtensionsChangedMsg) => void) => () => void;
}

const Ctx = createContext<WSApi | null>(null);
const WS_URL = `${location.protocol === 'https:' ? 'wss:' : 'ws:'}//${location.host}/ws`;
const REAUTH_MS = 14 * 60 * 1000;

async function issueAndAuth(ws: WebSocket) {
  let lastErr: unknown;
  for (let i = 0; i < 3; i++) {
    try {
      const { token } = await authClient.issueOneTimeToken({ scope: 'tmp:auth:ws:execute', tokenType: 'UUID', ttlSeconds: 900 });
      if (ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify({ type: 'auth', token }));
      return;
    } catch (e) { lastErr = e; await new Promise((r) => setTimeout(r, 400 * (i + 1))); }
  }
  throw lastErr;
}

export function WSProvider({ children }: { children: ReactNode }) {
  const store = useMemo(() => createDeviceStore(), []);
  const [connected, setConnected] = useState(false);
  const routerRef = useRef<WSRouter | null>(null);

  useEffect(() => {
    const router = createWSRouter({
      url: WS_URL,
      store,
      authenticate: issueAndAuth,
      onConnectedChange: setConnected,
      reauthMs: REAUTH_MS,
      onReauth: issueAndAuth,
    });
    routerRef.current = router;
    return () => router.close();
  }, [store]);

  const api = useMemo<WSApi>(() => ({
    store,
    connected,
    sendChat: (m, s) => routerRef.current?.sendChat(m, s),
    sendControl: (p) => routerRef.current?.sendControl(p),
    onChat: (h) => routerRef.current?.onChat(h) ?? (() => {}),
    onFloorplan: (h) => routerRef.current?.onFloorplan(h) ?? (() => {}),
    onExtensions: (h) => routerRef.current?.onExtensions(h) ?? (() => {}),
  }), [store, connected]);

  return <Ctx.Provider value={api}>{children}</Ctx.Provider>;
}

export function useWS(): WSApi {
  const v = useContext(Ctx);
  if (!v) throw new Error('useWS must be used within <WSProvider>');
  return v;
}
```

> 참고: web의 기존 `WSExtensionsChangedMsg`는 이제 `@omnihub/ui`에서 온다. M9 확장 화면이 web-local 타입을 import했다면 `import` 출처를 `@omnihub/ui`로 바꾼다(typecheck가 잡아줌).

- [ ] **Step 4: 타입체크 + 빌드 + dev 런타임 확인.** M9 확장 화면 등 `WSExtensionsChangedMsg` import 출처를 typecheck 에러에 따라 `@omnihub/ui`로 정정.

Run: `cd frontend/web && npx tsc --noEmit && npx vite build`
Expected: PASS. (필요 시 `ExtensionsAdmin.tsx`의 import 1줄 수정.)

- [ ] **Step 5: 커밋**

```bash
cd /Users/wempi/Documents/nextomnihome
git add packages/ui/src/wsRouter.ts packages/ui/src/index.ts frontend/web/src/WSContext.tsx frontend/web/src/routes/ExtensionsAdmin.tsx
git commit -F - <<'EOF'
feat(ui): WS 라우팅 코어(createWSRouter) auth-주입형 공유 추출 (§2-C)

소켓 생명주기·device_state→store·핸들러 레지스트리·재연결을 공유로 추출하고
auth 부트스트랩(OTT 출처)은 콜백 주입으로 분리. 웹은 browser SDK OTT 를 주입.
월패드는 동일 코어에 client-토큰/PIN-OTT 부트스트랩을 주입해 2-WS 운용.

Co-Authored-By: Claude Opus 4.8 (1M context) <noreply@anthropic.com>
EOF
```

---

## Phase 1 — 월패드 셸 · baseline 인증 · device WS

### Task 4: 토큰 부트스트랩 — Gateway 네트워크-게이트 브로커(백엔드) + 월패드 클라이언트(프런트)

> 하나의 응집 deliverable("월패드가 secret 없이 client 토큰을 얻는다")이라 백엔드 라우트 + 프런트 부트스트랩을 한 Task로 묶되, **2 커밋**(Go / TS)으로 분리한다.

**Files:**
- Create: `services/gateway/wallpad_bootstrap.go` — 브로커 핸들러(네트워크 게이트 + 서버측 client_credentials 대행).
- Create: `services/gateway/wallpad_bootstrap_test.go` — 게이트 통과/차단·토큰 반환 테스트.
- Modify: `services/gateway/main.go` — 라우트 1줄 등록.
- Modify: `frontend/wallpad/vite.config.ts` — base + proxy.
- Create: `frontend/wallpad/src/wallpadAuth.ts` — 브로커 부트스트랩 + REST 헬퍼.

**Interfaces:**
- 백엔드 produces: `GET /api/wallpad/bootstrap-token` (키리스) → `200 {"access_token": "<jwt>", "expires_in": <sec>}` · 신뢰 CIDR 밖 호출 → `403`.
- 프런트 produces:
  ```ts
  export function getClientToken(): Promise<string>;  // 브로커에서 받은 client 토큰(만료 60s 전 재요청). WS in-band·REST Bearer 공용.
  export function apiGet<T>(path: string): Promise<T>;
  export function apiPost<T>(path: string, body: unknown): Promise<T>;
  export function apiPatch<T>(path: string, body: unknown): Promise<T>;
  export function apiDelete(path: string): Promise<void>;
  ```
- **게이트웨이 통합 지점(소스에서 확인해 배선):** `jsonResponse(w, status, map[string]any{...})`(기존 헬퍼) · `loggingMiddleware(cors(...))` 라우트 래퍼(기존) · config 접근자(`s.cfg`/env 로드 패턴) · `AUTH_SERVER_URL`(기존 S2S base) · `log.Warn/Error`(shared logger). 신규 env 3개: `WALLPAD_S2S_CLIENT_ID`(기존·식별용 재사용) · **`WALLPAD_S2S_SECRET`**(신규 — 현재 auth-server seed env에만 존재, gateway에도 추가) · **`WALLPAD_BOOTSTRAP_TRUSTED_CIDR`**(신규, 예 `10.0.0.0/8` 또는 사설망).

#### 백엔드 — 브로커 라우트

- [ ] **Step 1: `wallpad_bootstrap.go` 작성** — 네트워크 게이트 → 서버측 client_credentials(`POST {AUTH_SERVER_URL}/auth/token`) → access_token만 반환. (구조체 필드/config 접근자는 기존 gateway 패턴에 맞춰 조정.)

```go
// services/gateway/wallpad_bootstrap.go
// 월패드 client 토큰 브로커(auth.md §2.1, 2026-06-30). 키리스·신뢰 네트워크 게이트.
// 브라우저는 secret 미보유 → Gateway 가 서버측 WALLPAD_S2S_SECRET 으로 client_credentials 대행,
// 결과 client JWT 만 반환(진짜 wallpad-s2s JWT → 이후 REST/WS 검증 경로 무변경, D26 #2·#3).
package main

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
)

// clientIP 는 XFF 첫 홉(Tyk 가 실 클라 IP 를 전달하는 배포 전제) 또는 RemoteAddr 에서 추출한다.
// ⚠️ 배포 검증: Tyk 가 X-Forwarded-For 에 실 클라 IP 를 싣는지 실측(아니면 게이트는 Tyk IP allowlist 로 이전).
func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		if i := bytes.IndexByte([]byte(xff), ','); i >= 0 {
			return string([]byte(xff)[:i])
		}
		return xff
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (s *GatewayServer) handleWallpadBootstrapToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "405 Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	// 네트워크 게이트 — 신뢰 CIDR 밖이면 403(브라우저에 자격 없음 → 토큰 탈취 차단).
	_, cidr, err := net.ParseCIDR(s.cfg.WallpadBootstrapTrustedCIDR)
	if err != nil {
		log.Error("invalid WALLPAD_BOOTSTRAP_TRUSTED_CIDR", "err", err)
		http.Error(w, "500 Internal Server Error", http.StatusInternalServerError)
		return
	}
	ip := net.ParseIP(clientIP(r))
	if ip == nil || !cidr.Contains(ip) {
		log.Warn("wallpad bootstrap denied: untrusted network", "ip", clientIP(r))
		http.Error(w, "403 Forbidden: untrusted network", http.StatusForbidden)
		return
	}
	// 서버측 client_credentials 대행(secret 은 서버 env 에만).
	reqBody, _ := json.Marshal(map[string]string{
		"grant_type":    "client_credentials",
		"client_id":     s.cfg.WallpadS2SClientID,
		"client_secret": s.cfg.WallpadS2SSecret,
	})
	resp, err := http.Post(s.cfg.AuthServerURL+"/auth/token", "application/json", bytes.NewReader(reqBody))
	if err != nil {
		log.Error("wallpad bootstrap: client_credentials exchange failed", "err", err)
		http.Error(w, "502 Bad Gateway", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		log.Error("wallpad bootstrap: auth-server rejected", "status", resp.StatusCode)
		http.Error(w, "502 Bad Gateway", http.StatusBadGateway)
		return
	}
	var tok struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tok); err != nil || tok.AccessToken == "" {
		log.Error("wallpad bootstrap: decode token failed", "err", err)
		http.Error(w, "502 Bad Gateway", http.StatusBadGateway)
		return
	}
	// access_token 만 반환(secret·기타 미노출).
	jsonResponse(w, http.StatusOK, map[string]any{"access_token": tok.AccessToken, "expires_in": tok.ExpiresIn})
}
```

- [ ] **Step 2: 라우트 등록 + config 필드 추가** — `main.go` 라우트 테이블에 1줄, config 구조체/로더에 3 env.

```go
// services/gateway/main.go — 라우트 등록(기존 /api/wallpad/* 라인들 옆).
http.HandleFunc("/api/wallpad/bootstrap-token", loggingMiddleware(cors(server.handleWallpadBootstrapToken))) // 키리스 브로커(네트워크 게이트, auth.md §2.1)
```
```go
// config 구조체에 추가(기존 WallpadS2SClientID 옆) + env 로더에서 os.Getenv 로 읽기.
//   WallpadS2SSecret            string  // WALLPAD_S2S_SECRET (서버측 전용, 번들 미노출)
//   WallpadBootstrapTrustedCIDR string  // WALLPAD_BOOTSTRAP_TRUSTED_CIDR (기본 예: 사설망 CIDR)
```

- [ ] **Step 3: `wallpad_bootstrap_test.go` 작성** — 게이트 통과(신뢰 IP→200·토큰)·차단(외부 IP→403). auth-server 는 `httptest` mock(기존 `wallpad_chatauth_test.go`의 mock 패턴 재사용).

```go
// services/gateway/wallpad_bootstrap_test.go
package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestBootstrapToken_TrustedNetworkReturnsToken(t *testing.T) {
	auth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"wallpad-jwt","token_type":"Bearer","expires_in":3600}`))
	}))
	defer auth.Close()
	s := newTestServer(t) // 기존 테스트 헬퍼; cfg.AuthServerURL=auth.URL, WallpadS2SSecret="x",
	s.cfg.AuthServerURL = auth.URL
	s.cfg.WallpadS2SClientID = "wallpad-s2s"
	s.cfg.WallpadS2SSecret = "secret"
	s.cfg.WallpadBootstrapTrustedCIDR = "10.0.0.0/8"

	req := httptest.NewRequest(http.MethodGet, "/api/wallpad/bootstrap-token", nil)
	req.Header.Set("X-Forwarded-For", "10.1.2.3")
	w := httptest.NewRecorder()
	s.handleWallpadBootstrapToken(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
}

func TestBootstrapToken_UntrustedNetworkDenied(t *testing.T) {
	s := newTestServer(t)
	s.cfg.WallpadBootstrapTrustedCIDR = "10.0.0.0/8"
	req := httptest.NewRequest(http.MethodGet, "/api/wallpad/bootstrap-token", nil)
	req.Header.Set("X-Forwarded-For", "203.0.113.9") // 공인 IP = 신뢰 밖
	w := httptest.NewRecorder()
	s.handleWallpadBootstrapToken(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d", w.Code)
	}
}
```

> `newTestServer`/`s.cfg` 의 실제 이름·생성 헬퍼는 기존 gateway 테스트(`wallpad_chatauth_test.go` 등)에서 확인해 정렬한다. mock 형태가 다르면 그 파일의 패턴을 따른다.

- [ ] **Step 4: Go 빌드·테스트·커밋**

Run: `cd services/gateway && go build ./... && go vet ./... && go test ./...`
Expected: PASS(신규 테스트 2 포함).

```bash
cd /Users/wempi/Documents/nextomnihome
git add services/gateway/wallpad_bootstrap.go services/gateway/wallpad_bootstrap_test.go services/gateway/main.go
git commit -F - <<'EOF'
feat(gateway): 월패드 client 토큰 브로커 (네트워크 게이트, auth.md §2.1)

GET /api/wallpad/bootstrap-token (키리스) — 신뢰 CIDR(WALLPAD_BOOTSTRAP_
TRUSTED_CIDR) 밖이면 403. 통과 시 서버측 WALLPAD_S2S_SECRET 으로
client_credentials 대행 → client JWT 만 반환(진짜 wallpad-s2s JWT, 이후
REST/WS 검증 경로 무변경). 브라우저는 secret 미보유. 테스트 2.

Co-Authored-By: Claude Opus 4.8 (1M context) <noreply@anthropic.com>
EOF
```

#### 프런트 — 부트스트랩 클라이언트

- [ ] **Step 5: `vite.config.ts`** — base + dev proxy(web와 동일 타깃).

```ts
// frontend/wallpad/vite.config.ts (전체 교체)
import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';

// 월패드는 web 컨테이너의 /wallpad/ 에 호스팅(svc-gateway.md). dev proxy 는 web 과 동일 게이트웨이.
export default defineConfig({
  base: '/wallpad/',
  plugins: [react()],
  server: {
    proxy: {
      '/api': { target: 'http://localhost:8080', changeOrigin: true },
      '/idp': { target: 'http://localhost:8080', changeOrigin: true },
      '/ws': { target: 'ws://localhost:8080', ws: true, changeOrigin: true },
    },
  },
});
```

- [ ] **Step 6: `wallpadAuth.ts`** — **브로커**에서 client 토큰 부트스트랩(secret 미보유) + REST 헬퍼. 토큰은 만료 60s 전 재요청.

```ts
// frontend/wallpad/src/wallpadAuth.ts
// 월패드 baseline 인증(auth.md §2.1) — secret 미보유. Gateway 네트워크-게이트 브로커에서 client 토큰 수령.
// 이 토큰을 WS in-band(④[B])·REST Bearer 공용으로 쓴다. /internal 미접근. PIN 위임은 별도(chatSession.ts).
let cached: { token: string; expMs: number } | null = null;
let inflight: Promise<string> | null = null;

export async function getClientToken(): Promise<string> {
  if (cached && Date.now() < cached.expMs - 60_000) return cached.token;
  if (inflight) return inflight;
  inflight = (async () => {
    const res = await fetch('/api/wallpad/bootstrap-token'); // 키리스·네트워크 게이트(secret 미전송)
    if (!res.ok) throw new Error(`bootstrap-token → ${res.status}`);
    const j = (await res.json()) as { access_token: string; expires_in: number };
    cached = { token: j.access_token, expMs: Date.now() + j.expires_in * 1000 };
    inflight = null;
    return cached.token;
  })();
  try { return await inflight; } catch (e) { inflight = null; throw e; }
}

async function authedFetch(path: string, init?: RequestInit): Promise<Response> {
  const token = await getClientToken();
  return fetch(path, { ...init, headers: { ...(init?.headers ?? {}), Authorization: `Bearer ${token}` } });
}

export async function apiGet<T>(path: string): Promise<T> {
  const res = await authedFetch(path);
  if (!res.ok) throw new Error(`GET ${path} → ${res.status}`);
  return res.json() as Promise<T>;
}
export async function apiPost<T>(path: string, body: unknown): Promise<T> {
  const res = await authedFetch(path, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
  if (!res.ok) throw new Error(`POST ${path} → ${res.status}`);
  return res.json() as Promise<T>;
}
export async function apiPatch<T>(path: string, body: unknown): Promise<T> {
  const res = await authedFetch(path, { method: 'PATCH', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
  if (!res.ok) throw new Error(`PATCH ${path} → ${res.status}`);
  return res.json() as Promise<T>;
}
export async function apiDelete(path: string): Promise<void> {
  const res = await authedFetch(path, { method: 'DELETE' });
  if (!res.ok) throw new Error(`DELETE ${path} → ${res.status}`);
}
```

> 참고: 브라우저는 secret env가 없으므로 `vite-env.d.ts`의 `VITE_WALLPAD_S2S_*` 선언은 **불필요**(생성 안 함). `package.json`의 `@omnihub/ui` 의존은 이미 존재(확인됨).

- [ ] **Step 7: 타입체크 + 빌드**

Run: `cd frontend/wallpad && npx tsc --noEmit && npx vite build`
Expected: PASS. (app.tsx는 아직 prototype이라 `@omnihub/ui` import가 깨질 수 있음 — Task 6에서 재작성하므로, 이 단계는 신규 파일만 컴파일 확인. 깨지면 Task 6에서 해소.)

- [ ] **Step 8: 커밋**

```bash
cd /Users/wempi/Documents/nextomnihome
git add frontend/wallpad/vite.config.ts frontend/wallpad/src/wallpadAuth.ts
git commit -F - <<'EOF'
feat(wallpad): 브로커 부트스트랩 인증 모듈 + base/proxy (auth.md §2.1)

브라우저는 secret 미보유 — GET /api/wallpad/bootstrap-token(네트워크 게이트)
에서 client 토큰 수령(만료 60s 전 재요청·in-band/REST 공용) + Bearer REST 헬퍼.
base=/wallpad/, dev proxy=게이트웨이.

Co-Authored-By: Claude Opus 4.8 (1M context) <noreply@anthropic.com>
EOF
```

---

### Task 5: device-baseline WebSocket

**Files:**
- Create: `frontend/wallpad/src/wallpadWS.ts`

**Interfaces:**
- Consumes: `createWSRouter`·`createDeviceStore`(`@omnihub/ui`), `getClientToken`(wallpadAuth.ts).
- Produces:
  ```ts
  // device-baseline WS(상시·무PIN). in-band client 토큰 핸드셰이크 + silent 재인증(client 토큰 재발급).
  export function createBaselineWS(store: DeviceStore, onConnectedChange: (c: boolean) => void): WSRouter;
  ```
- **설계 근거(§4·auth.md §2.1):** device WS는 in-band **client JWT**(2-dot)를 `{type:auth}`로 보내면 Gateway `resolveWSToken`이 `VerifyServiceToken`→wallpad→`omnihub:resident` 기기세션 매핑. 재인증 ⑤는 **같은 신원 갱신**(client 토큰 재발급)이라 silent 가능(chat user WS와 달리 만료=종료 아님).

- [ ] **Step 1: `wallpadWS.ts` 작성**

```ts
// frontend/wallpad/src/wallpadWS.ts
// device-baseline WS(§4·auth.md §2.1 ④[B]) — in-band client 토큰. chat 은 별도 user WS(chatSession.ts).
import { createWSRouter, type DeviceStore, type WSRouter } from '@omnihub/ui';

const WS_URL = `${location.protocol === 'https:' ? 'wss:' : 'ws:'}//${location.host}/ws`;
const REAUTH_MS = 14 * 60 * 1000; // baseline 은 silent 재인증 가능(같은 client 신원 갱신)

import { getClientToken } from './wallpadAuth';

async function authWithClientToken(ws: WebSocket) {
  const token = await getClientToken(); // 2-dot JWT → Gateway VerifyServiceToken → resident 기기세션
  if (ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify({ type: 'auth', token }));
}

export function createBaselineWS(store: DeviceStore, onConnectedChange: (c: boolean) => void): WSRouter {
  return createWSRouter({
    url: WS_URL,
    store,
    authenticate: authWithClientToken,
    onConnectedChange,
    reauthMs: REAUTH_MS,
    onReauth: authWithClientToken,
  });
}
```

- [ ] **Step 2: 타입체크**

Run: `cd frontend/wallpad && npx tsc --noEmit`
Expected: `wallpadWS.ts` 에러 0(app.tsx prototype 잔존 에러는 Task 6에서 해소).

- [ ] **Step 3: 커밋**

```bash
cd /Users/wempi/Documents/nextomnihome
git add frontend/wallpad/src/wallpadWS.ts
git commit -F - <<'EOF'
feat(wallpad): device-baseline WS (in-band client 토큰·silent 재인증, §4)

공유 createWSRouter 에 client-토큰 핸드셰이크를 주입. 재인증은 같은 client
신원 갱신이라 silent(chat user WS 와 달리 만료=종료 아님).

Co-Authored-By: Claude Opus 4.8 (1M context) <noreply@anthropic.com>
EOF
```

---

### Task 6: 앱 셸 + 헤더 (prototype 폐기·재작성)

**Files:**
- Rewrite: `frontend/wallpad/src/app.tsx`
- Create: `frontend/wallpad/src/components/Header.tsx`
- Delete: `frontend/wallpad/src/components/HomeControl.tsx`·`FamilyState.tsx`·`ChatConsole.tsx`·`DeviceCard.tsx`(구 prototype — Phase 2/3에서 신규 대체)

**Interfaces:**
- Consumes: `createDeviceStore`·`useDeviceStore`(`@omnihub/ui`), `createBaselineWS`(wallpadWS.ts), `apiGet`(wallpadAuth.ts).
- Produces: `App` 루트. 제어 캔버스(Task 7)·chat 드로어(Task 9)는 이후 Task가 마운트.

- [ ] **Step 1: 구 prototype 컴포넌트 삭제**

```bash
cd /Users/wempi/Documents/nextomnihome
git rm frontend/wallpad/src/components/HomeControl.tsx frontend/wallpad/src/components/FamilyState.tsx frontend/wallpad/src/components/ChatConsole.tsx frontend/wallpad/src/components/DeviceCard.tsx
```

- [ ] **Step 2: `Header.tsx` 작성** — Logo · 시간 · 날씨 · 미할당 배지(정보성) · [💬 대화]. 미할당/커미셔닝 표시는 props로 받음.

```tsx
// frontend/wallpad/src/components/Header.tsx
// 월패드 헤더(§2-1) — 미할당 배지=정보성 only(액션 없음), [💬 대화]=chat 드로어 호출.
import { useEffect, useState } from 'react';

export function Header({
  weather, unassignedCount, onOpenChat,
}: {
  weather: string | null;
  unassignedCount: number;
  onOpenChat: () => void;
}) {
  const [now, setNow] = useState(() => new Date());
  useEffect(() => { const t = setInterval(() => setNow(new Date()), 1000); return () => clearInterval(t); }, []);
  const timeStr = now.toLocaleString('ko-KR', { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit', hour12: false });
  return (
    <header className="wp-header">
      <span className="wp-logo">OmniHub</span>
      <span className="wp-time">{timeStr}</span>
      {weather && <span className="wp-weather">{weather}</span>}
      <span className="wp-spacer" />
      {unassignedCount > 0 && (
        <span className="wp-unassigned" title="새 기기 — 폰/웹에서 배정">새 기기 {unassignedCount}</span>
      )}
      <button className="wp-chat-btn" onClick={onOpenChat}>💬 대화</button>
    </header>
  );
}
```

- [ ] **Step 3: `app.tsx` 재작성** — 스토어·baseline WS 소유, 날씨/미할당/공간/기기 로드, 헤더·캔버스·(드로어 placeholder) 마운트. 미할당·커미셔닝 WS 수신은 onChat 라우팅 외 별도 처리가 필요하므로, baseline 라우터의 `onChat`은 사용 안 하고(드로어가 user WS 소유), `unassigned_changed`/`commissioning_result`는 라우터 미분류로 `onChat`에 흘러옴 → 여기서 타입 분기 처리.

> **설계 노트:** `wsRouter`는 `device_state`/`floorplan_changed`/`extensions_changed`만 명시 분기하고 나머지는 `chatHandlers`로 보낸다. 월패드 baseline WS에는 chat이 없으므로(chat은 user WS), baseline의 `onChat`을 **시스템 이벤트 싱크**(`unassigned_changed`·`commissioning_result`)로 쓴다.

```tsx
// frontend/wallpad/src/app.tsx (전체 교체 — prototype 폐기)
import { StrictMode, useEffect, useMemo, useRef, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { createDeviceStore, useDeviceStore, type WSRouter } from '@omnihub/ui';
import { createBaselineWS } from './wallpadWS';
import { apiGet } from './wallpadAuth';
import { Header } from './components/Header';
import { ControlCanvas } from './components/ControlCanvas';   // Task 7
import { ChatDrawer } from './components/ChatDrawer';         // Task 9
import './app.css';

interface Space { id: string; name: string; }
interface WallpadDevice { node_id: string; endpoint_id: number; label: string; space_id: string; device_type: number; }

function App() {
  const store = useMemo(() => createDeviceStore(), []);
  const states = useDeviceStore(store);
  const [connected, setConnected] = useState(false);
  const [spaces, setSpaces] = useState<Space[]>([]);
  const [devices, setDevices] = useState<WallpadDevice[]>([]);
  const [weather, setWeather] = useState<string | null>(null);
  const [unassignedCount, setUnassignedCount] = useState(0);
  const [toast, setToast] = useState<string | null>(null);
  const [chatOpen, setChatOpen] = useState(false);
  const wsRef = useRef<WSRouter | null>(null);

  useEffect(() => {
    const ws = createBaselineWS(store, setConnected);
    wsRef.current = ws;
    // baseline WS 엔 chat 없음 → onChat 싱크를 시스템 이벤트(미할당·커미셔닝)에 전용.
    const off = ws.onChat((m: any) => {
      if (m?.type === 'unassigned_changed') setUnassignedCount(m.unassigned_count ?? 0);
      else if (m?.type === 'commissioning_result') {
        setToast(m.ok ? `새 기기 추가됨: ${m.name ?? ''}` : `커미셔닝 실패`);
        setTimeout(() => setToast(null), 4000);
      }
    });
    return () => { off(); ws.close(); };
  }, [store]);

  useEffect(() => {
    apiGet<Space[]>('/api/spaces').then((d) => setSpaces(d ?? [])).catch(console.error);
    apiGet<{ assigned: WallpadDevice[]; unassigned?: unknown[] }>('/api/devices')
      .then((d) => { setDevices(d.assigned ?? []); setUnassignedCount(d.unassigned?.length ?? 0); })
      .catch(console.error);
    apiGet<{ summary?: string }>('/api/weather').then((w) => setWeather(w.summary ?? null)).catch(() => {});
  }, []);

  const onControl = (d: WallpadDevice, on: boolean) => {
    store.optimistic(d.node_id, d.endpoint_id, 6, 'onOff', on ? 1 : 0, 2000, () => {
      setToast(`${d.label || d.node_id} 응답 없음 — 이전 상태로 복원`);
      setTimeout(() => setToast(null), 3000);
    });
    wsRef.current?.sendControl({ node_id: d.node_id, ep: d.endpoint_id, cl: 6, command: on ? 'on' : 'off' });
  };

  return (
    <div className="wp-shell">
      <Header weather={weather} unassignedCount={unassignedCount} onOpenChat={() => setChatOpen(true)} />
      {!connected && <div className="wp-banner">실시간 연결 중…</div>}
      {toast && <div className="wp-toast">{toast}</div>}
      <main className="wp-canvas">
        <ControlCanvas spaces={spaces} devices={devices} states={states} onToggle={onControl} />
      </main>
      <ChatDrawer open={chatOpen} onClose={() => setChatOpen(false)} />
    </div>
  );
}

const rootEl = document.getElementById('root');
if (rootEl) createRoot(rootEl).render(<StrictMode><App /></StrictMode>);
```

> **참고:** 이 단계에서 `ControlCanvas`(Task 7)·`ChatDrawer`(Task 9)는 아직 없으므로 **import가 깨진다**. 그래서 Task 6의 빌드 게이트는 Task 7·9 완료 후 통과한다 — 아래 Step 4는 **부분 타입체크**로 app.tsx 자체 문법만 확인하고, 전체 빌드 통과는 Task 7 말미에서 한다. (대안: Task 7·9를 먼저 쓰고 app.tsx를 마지막에 교체. subagent-driven 실행 시 Task 6→7→9 순서를 한 리뷰 단위로 묶어도 됨.)

- [ ] **Step 4: 문법 확인(부분)** — app.tsx 단독 import 미해결은 예상됨. 진행을 위해 임시로 `ControlCanvas`·`ChatDrawer`를 빈 스텁으로 만들 수도 있으나, **권장: Task 7·9를 이어서 완료 후 Task 7 Step 말미 빌드로 일괄 게이트.** 여기선 커밋만 분리.

- [ ] **Step 5: 커밋(WIP 셸)**

```bash
cd /Users/wempi/Documents/nextomnihome
git add -A frontend/wallpad/src/app.tsx frontend/wallpad/src/components/Header.tsx
git commit -F - <<'EOF'
feat(wallpad): 앱 셸 + 헤더 재작성, 구 prototype 폐기 (§2-1)

3-pane prototype(HomeControl/FamilyState/ChatConsole/구 DeviceCard) 삭제.
셸=헤더(미할당 배지 정보성·[💬 대화])+제어 캔버스+chat 드로어 마운트.
baseline WS onChat 싱크를 시스템 이벤트(미할당·커미셔닝 토스트)에 전용.
ControlCanvas/ChatDrawer 는 다음 Task — 전체 빌드는 Task 7 말미 게이트.

Co-Authored-By: Claude Opus 4.8 (1M context) <noreply@anthropic.com>
EOF
```

---

## Phase 2 — 제어 풀 캔버스

### Task 7: ControlCanvas (공간 탭 + 기기 카드 그리드)

**Files:**
- Create: `frontend/wallpad/src/components/ControlCanvas.tsx`

**Interfaces:**
- Consumes: `DeviceCardView`·`DeviceCardModel`·`DeviceStateMap`(`@omnihub/ui`).
- Produces:
  ```ts
  export function ControlCanvas(props: {
    spaces: { id: string; name: string }[];
    devices: { node_id: string; endpoint_id: number; label: string; space_id: string; device_type: number }[];
    states: DeviceStateMap;
    onToggle: (d: DeviceCardModel, on: boolean) => void;
  }): JSX.Element;
  ```
- **설계 근거(§2-1):** MVP = 카드 그리드(평면도 풀 캔버스는 post-MVP §13, 본 플랜 범위 밖 — 그리드 폴백이 정상 동작). 공간 탭으로 필터, 카드는 공유 `DeviceCardView`(canon ko·역할별 렌더 내장).

- [ ] **Step 1: `ControlCanvas.tsx` 작성**

```tsx
// frontend/wallpad/src/components/ControlCanvas.tsx
// 제어 풀 캔버스(§2-1) — 공간 탭 + 기기 카드 그리드. MVP=그리드(평면도 풀캔버스는 post-MVP §13).
import { useState } from 'react';
import { DeviceCardView, type DeviceCardModel, type DeviceStateMap } from '@omnihub/ui';

export function ControlCanvas({
  spaces, devices, states, onToggle,
}: {
  spaces: { id: string; name: string }[];
  devices: DeviceCardModel[];
  states: DeviceStateMap;
  onToggle: (d: DeviceCardModel, on: boolean) => void;
}) {
  const [active, setActive] = useState<string | null>(null);
  const current = active ?? spaces[0]?.id ?? null;
  const shown = devices.filter((d) => d.space_id === current);

  return (
    <section className="wp-control">
      <div className="wp-space-tabs">
        {spaces.map((s) => (
          <button key={s.id} className={`wp-space-tab${current === s.id ? ' active' : ''}`} onClick={() => setActive(s.id)}>
            {s.name}
          </button>
        ))}
      </div>
      <div className="wp-device-grid">
        {shown.length === 0 ? (
          <div className="wp-empty">이 공간에 등록된 기기가 없습니다</div>
        ) : (
          shown.map((d) => (
            <DeviceCardView key={`${d.node_id}:${d.endpoint_id}`} device={d} states={states} onToggle={onToggle} />
          ))
        )}
      </div>
    </section>
  );
}
```

- [ ] **Step 2: 타입체크 + 빌드(Task 6 셸 게이트)** — 단, `ChatDrawer`(Task 9)가 아직 없으면 app.tsx import가 깨진다. **Task 9까지 완료 후** 본 빌드를 통과시킨다. (subagent-driven: Task 7·8·9를 한 묶음 리뷰로.)

Run(Task 9 완료 후): `cd frontend/wallpad && npx tsc --noEmit && npx vite build`
Expected: PASS.

- [ ] **Step 3: 커밋**

```bash
cd /Users/wempi/Documents/nextomnihome
git add frontend/wallpad/src/components/ControlCanvas.tsx
git commit -F - <<'EOF'
feat(wallpad): 제어 풀 캔버스 — 공간 탭 + 기기 카드 그리드 (§2-1)

공유 DeviceCardView 소비(canon ko·역할별 렌더). MVP=그리드, 평면도 풀캔버스는
post-MVP(§13). 낙관/롤백은 셸 store.optimistic + WS control.

Co-Authored-By: Claude Opus 4.8 (1M context) <noreply@anthropic.com>
EOF
```

---

## Phase 3 — chat 호출 드로어 + PIN 위임

### Task 8: chat 세션 모듈 (PIN 위임 → OTT → user WS)

**Files:**
- Create: `frontend/wallpad/src/chatSession.ts`

**Interfaces:**
- Consumes: `createWSRouter`·`createDeviceStore`·`WSRouter`·`WSChatMsg`(`@omnihub/ui`), `apiPost`(wallpadAuth.ts).
- Produces:
  ```ts
  export interface Member { id: string; name: string; }
  export function fetchMembers(): Promise<Member[]>;                 // GET /api/wallpad/members → {members:[{id,name}]}
  // PIN 위임 → OTT → user WS first-auth. 성공 시 WSRouter(chat 전용) 반환. 실패 시 throw(코드 보존).
  export function openChatSession(opts: {
    userId: string; pin: string;
    onChat: (m: WSChatMsg) => void;
    onClosed: () => void;       // 만료/끊김 → 드로어가 CLOSED 복귀
  }): Promise<{ router: WSRouter; sessionId: string }>;
  export class PinError extends Error { code: string; status: number; }
  ```
- **설계 근거(§2-1 상태머신·auth.md §2.9):** 월패드 `POST /api/wallpad/chat-auth {user_id,pin}` → `{token: OTT, scope}` 또는 PIN 에러(`{error,message}`+상태). OTT로 **새 user WS**를 `{type:auth,token:OTT}` first-auth(device WS 재사용 금지 — 신원 전환=재연결). PIN 토큰은 refresh 없음 → 만료=세션 종료(silent 재인증 불가, §2-1 C).

- [ ] **Step 1: `chatSession.ts` 작성**

```ts
// frontend/wallpad/src/chatSession.ts
// chat 호출 세션(§2-1·auth.md §2.9) — 이름+PIN → /api/wallpad/chat-auth → OTT → 새 user WS first-auth.
// PIN 토큰은 refresh 없음 → 만료=세션 종료(재인증 불가, §2-1 C). device WS 와 분리된 두 번째 소켓.
import { createWSRouter, createDeviceStore, type WSRouter, type WSChatMsg } from '@omnihub/ui';
import { apiPost } from './wallpadAuth';

const WS_URL = `${location.protocol === 'https:' ? 'wss:' : 'ws:'}//${location.host}/ws`;

export interface Member { id: string; name: string; }

export async function fetchMembers(): Promise<Member[]> {
  const r = await apiPost<{ members: Member[] }>; // placeholder to satisfy TS — replaced below
  void r;
  return (await (await fetch('/api/wallpad/members', { headers: await bearer() })).json()).members ?? [];
}

// 위 fetchMembers 의 GET 헬퍼(인증 필요). wallpadAuth 의 apiGet 를 쓰는 게 더 단순 → 실제 구현:
import { apiGet } from './wallpadAuth';
async function bearer(): Promise<HeadersInit> { return {}; } // unused — fetchMembers 를 apiGet 로 대체(아래)

export class PinError extends Error {
  code: string; status: number;
  constructor(code: string, status: number, message: string) { super(message); this.code = code; this.status = status; }
}

export async function openChatSession(opts: {
  userId: string; pin: string;
  onChat: (m: WSChatMsg) => void;
  onClosed: () => void;
}): Promise<{ router: WSRouter; sessionId: string }> {
  // ② chat-auth → OTT (Gateway 가 PIN 위임·OTT 발급 중개). 200={token,scope} / 4xx={error,message}.
  let ott: string;
  try {
    const res = await apiPost<{ token: string; scope: string }>('/api/wallpad/chat-auth', { user_id: opts.userId, pin: opts.pin });
    ott = res.token;
  } catch (e) {
    // apiPost 는 비-2xx 시 throw(Error with status text). chat-auth 의 PIN 에러 바디를 살리려면 직접 fetch.
    throw e;
  }
  const sessionId = `wp-${crypto.randomUUID()}`;
  const store = createDeviceStore(); // user WS 의 device_state 는 미사용(드로어=chat 전용)이나 라우터 계약상 필요
  const router = createWSRouter({
    url: WS_URL,
    store,
    authenticate: async (ws) => {
      if (ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify({ type: 'auth', token: ott })); // OTT(0-dot) → user 세션
    },
    onConnectedChange: (c) => { if (!c) opts.onClosed(); }, // 만료/끊김 → 종료(재인증 불가)
    // reauthMs 미설정 — PIN 토큰 refresh 없음(§2-1 C). 만료 시 onClosed.
  });
  router.onChat(opts.onChat);
  return { router, sessionId };
}
```

> **구현 정리(Step 1 작성 시 적용):** 위 `fetchMembers`의 placeholder 잔재를 제거하고 아래 최종형으로 작성한다 — `apiGet` 사용. PIN 에러 바디(`{error,message}`) 보존을 위해 `openChatSession`의 chat-auth 호출은 `apiPost` 대신 직접 `fetch`로 상태·바디를 읽어 `PinError`로 변환한다.

```ts
// chatSession.ts — fetchMembers 최종형 + chat-auth 직접 fetch(PIN 에러 보존). 위 placeholder 대체.
import { apiGet, getClientToken } from './wallpadAuth';

export async function fetchMembers(): Promise<Member[]> {
  const r = await apiGet<{ members: Member[] }>('/api/wallpad/members');
  return r.members ?? [];
}

async function chatAuth(userId: string, pin: string): Promise<string> {
  const token = await getClientToken();
  const res = await fetch('/api/wallpad/chat-auth', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', Authorization: `Bearer ${token}` },
    body: JSON.stringify({ user_id: userId, pin }),
  });
  if (res.ok) return ((await res.json()) as { token: string }).token;
  // PIN 도메인 에러: {error, message} + 상태(401 invalid_pin·403 pin_locked 등). 재시도 금지(lockout 보호).
  let code = 'chat_auth_failed', message = `chat-auth → ${res.status}`;
  try { const b = (await res.json()) as { error?: string; message?: string }; code = b.error ?? code; message = b.message ?? message; } catch { /* non-JSON */ }
  throw new PinError(code, res.status, message);
}
```

> 최종 `openChatSession`은 `apiPost(...)` 호출부를 `const ott = await chatAuth(opts.userId, opts.pin);`로 바꾼다(try/catch 제거 — `chatAuth`가 `PinError`를 throw). 위 첫 코드블록의 `bearer()`·미사용 import·placeholder는 작성 시 전부 제거한다.

- [ ] **Step 2: 타입체크**

Run: `cd frontend/wallpad && npx tsc --noEmit`
Expected: `chatSession.ts` 에러 0(placeholder·미사용 import 제거 후). app.tsx 전체 빌드는 Task 9 후.

- [ ] **Step 3: 커밋**

```bash
cd /Users/wempi/Documents/nextomnihome
git add frontend/wallpad/src/chatSession.ts
git commit -F - <<'EOF'
feat(wallpad): chat 세션 모듈 — PIN 위임→OTT→user WS (§2-1·auth.md §2.9)

fetchMembers(GET /api/wallpad/members) + openChatSession(POST chat-auth →
OTT → 새 user WS first-auth, device WS 와 분리). PIN 에러(invalid_pin·
pin_locked) 코드·상태 보존(재시도 금지). 토큰 refresh 없음 → 만료=종료.

Co-Authored-By: Claude Opus 4.8 (1M context) <noreply@anthropic.com>
EOF
```

---

### Task 9: ChatDrawer (이름 피커 + PIN 패드 + 드로어 + 상태머신)

**Files:**
- Create: `frontend/wallpad/src/components/ChatDrawer.tsx`

**Interfaces:**
- Consumes: `ChatLog`·`ChatComposer`·`ChatEntry`(`@omnihub/ui`), `fetchMembers`·`openChatSession`·`PinError`·`Member`(chatSession.ts).
- Produces: `ChatDrawer({ open, onClose })`.
- **설계 근거(§2-1 상태머신):** CLOSED→AUTH(이름 피커+PIN)→ACTIVE(드로어·스트리밍). 종료 = ① 무활동 3분 ② 사용자 닫기 ③ OTT 만료. 닫힘 시 **대화 클리어**(공용 단말 프라이버시). PIN 불일치=재시도, `pin_locked`=잠금 안내.

- [ ] **Step 1: `ChatDrawer.tsx` 작성**

```tsx
// frontend/wallpad/src/components/ChatDrawer.tsx
// chat 호출 드로어(§2-1 상태머신) — CLOSED→AUTH(이름+PIN)→ACTIVE. 무활동 3분·닫기·만료 시 클리어+종료.
import { useCallback, useEffect, useRef, useState } from 'react';
import { ChatLog, ChatComposer, type ChatEntry, type WSChatMsg, type WSRouter } from '@omnihub/ui';
import { fetchMembers, openChatSession, PinError, type Member } from '../chatSession';

const IDLE_MS = 3 * 60 * 1000; // 무활동 3분(§2-1 A)

type Phase = 'auth' | 'connecting' | 'active';

export function ChatDrawer({ open, onClose }: { open: boolean; onClose: () => void }) {
  const [phase, setPhase] = useState<Phase>('auth');
  const [members, setMembers] = useState<Member[]>([]);
  const [selected, setSelected] = useState<Member | null>(null);
  const [pin, setPin] = useState('');
  const [authError, setAuthError] = useState<string | null>(null);
  const [entries, setEntries] = useState<ChatEntry[]>([]);
  const [busy, setBusy] = useState(false);
  const routerRef = useRef<WSRouter | null>(null);
  const sessionIdRef = useRef<string>('');
  const pendingId = useRef<string | null>(null);
  const idleTimer = useRef<ReturnType<typeof setTimeout> | null>(null);

  // --- 종료/클리어 ---
  const teardown = useCallback(() => {
    if (idleTimer.current) { clearTimeout(idleTimer.current); idleTimer.current = null; }
    routerRef.current?.close();
    routerRef.current = null;
    setPhase('auth'); setSelected(null); setPin(''); setAuthError(null);
    setEntries([]); setBusy(false); pendingId.current = null;
  }, []);

  const close = useCallback(() => { teardown(); onClose(); }, [teardown, onClose]);

  const bumpIdle = useCallback(() => {
    if (idleTimer.current) clearTimeout(idleTimer.current);
    idleTimer.current = setTimeout(() => close(), IDLE_MS); // 무활동 3분 → 자동 닫힘
  }, [close]);

  // 열릴 때 이름 로스터 로드. 닫힐 때 teardown.
  useEffect(() => {
    if (!open) { teardown(); return; }
    fetchMembers().then(setMembers).catch(() => setAuthError('구성원 목록을 불러오지 못했습니다'));
  }, [open, teardown]);

  // --- 인증 ---
  const submitPin = async () => {
    if (!selected || pin.length < 4) return;
    setPhase('connecting'); setAuthError(null);
    try {
      const { router, sessionId } = await openChatSession({
        userId: selected.id, pin,
        onChat: (m: WSChatMsg) => {
          const id = pendingId.current;
          if (!id) return;
          if (m.error) { setEntries((p) => p.map((e) => e.id === id ? { ...e, content: m.error!, pending: false } : e)); setBusy(false); pendingId.current = null; return; }
          if (m.token) setEntries((p) => p.map((e) => e.id === id ? { ...e, content: e.content + m.token } : e));
          if (m.done) { setEntries((p) => p.map((e) => e.id === id ? { ...e, pending: false } : e)); setBusy(false); pendingId.current = null; }
        },
        onClosed: () => { setAuthError('세션 만료 — 다시 인증해 주세요'); teardown(); }, // 만료=종료(§2-1 C)
      });
      routerRef.current = router;
      sessionIdRef.current = sessionId;
      setPhase('active'); setPin('');
      bumpIdle();
    } catch (e) {
      if (e instanceof PinError) {
        setAuthError(e.code === 'pin_locked' ? '잠금 상태 — 잠시 후 다시 시도' : 'PIN이 일치하지 않습니다');
      } else {
        setAuthError('인증에 실패했습니다');
      }
      setPhase('auth'); setPin('');
    }
  };

  const send = (text: string) => {
    const uid = `u-${Date.now()}`, aid = `a-${Date.now()}`;
    setEntries((p) => [...p, { id: uid, role: 'user', content: text }, { id: aid, role: 'assistant', content: '', pending: true }]);
    pendingId.current = aid; setBusy(true);
    routerRef.current?.sendChat(text, sessionIdRef.current);
    bumpIdle();
  };

  if (!open) return null;
  return (
    <>
      <div className="wp-drawer-scrim" onClick={close} />
      <aside className="wp-drawer" onClick={bumpIdle}>
        <div className="wp-drawer-head">
          <span>{phase === 'active' && selected ? `${selected.name} 님` : '대화하기'}</span>
          <button className="wp-drawer-close" onClick={close}>✕</button>
        </div>

        {phase !== 'active' ? (
          <div className="wp-auth">
            <div className="wp-auth-label">이름을 선택하세요</div>
            <div className="wp-member-list">
              {members.map((m) => (
                <button key={m.id} className={`wp-member${selected?.id === m.id ? ' active' : ''}`} onClick={() => { setSelected(m); setAuthError(null); }}>
                  {m.name}
                </button>
              ))}
            </div>
            {selected && (
              <>
                <div className="wp-auth-label">PIN 입력 (4~6자리)</div>
                <input
                  className="wp-pin" type="password" inputMode="numeric" autoFocus
                  value={pin} maxLength={6}
                  onChange={(e) => setPin(e.target.value.replace(/\D/g, ''))}
                  onKeyDown={(e) => { if (e.key === 'Enter') submitPin(); }}
                  disabled={phase === 'connecting'}
                />
                <button className="wp-pin-submit" onClick={submitPin} disabled={phase === 'connecting' || pin.length < 4}>
                  {phase === 'connecting' ? '확인 중…' : '확인'}
                </button>
              </>
            )}
            {authError && <div className="wp-auth-error">{authError}</div>}
          </div>
        ) : (
          <>
            <ChatLog entries={entries} emptyHint='무엇이든 물어보거나 명령해 보세요.' />
            <ChatComposer disabled={busy} placeholder="메시지 입력…" onSend={send} />
          </>
        )}
      </aside>
    </>
  );
}
```

- [ ] **Step 2: 타입체크 + 전체 빌드(Task 6·7·9 일괄 게이트)**

Run: `cd frontend/wallpad && npx tsc --noEmit && npx vite build`
Expected: PASS — app.tsx의 `ControlCanvas`·`ChatDrawer` import 해소, 전체 컴파일 통과.

- [ ] **Step 3: 커밋**

```bash
cd /Users/wempi/Documents/nextomnihome
git add frontend/wallpad/src/components/ChatDrawer.tsx
git commit -F - <<'EOF'
feat(wallpad): chat 호출 드로어 + PIN 상태머신 (§2-1)

CLOSED→AUTH(이름 피커+PIN 4~6)→ACTIVE 드로어(공유 ChatLog/ChatComposer).
종료=무활동 3분·닫기·OTT 만료, 닫힘 시 대화 클리어(공용 단말 프라이버시).
pin_locked/불일치 분기 안내. 공유 chat 프리미티브 재사용.

Co-Authored-By: Claude Opus 4.8 (1M context) <noreply@anthropic.com>
EOF
```

---

### Task 10: 스타일 + 통합 마감 (Vanilla CSS · 키오스크 레이아웃)

**Files:**
- Create: `frontend/wallpad/src/app.css`

**Interfaces:** 없음(순수 스타일). class 계약 = 위 컴포넌트들이 쓴 클래스명.

- **설계 근거(§2-2):** 고정 가로 ≥1024px 키오스크, 리플로우 없음. 제어 풀 캔버스가 베이스, chat 드로어는 우측 슬라이드 오버레이.

- [ ] **Step 1: `app.css` 작성** — web `app.css`의 Vanilla CSS·디자인 토큰 관례를 따른다(존재 시 `@omnihub/ui/styles/*` import; 없으면 로컬 변수). 필수 규칙:

```css
/* frontend/wallpad/src/app.css */
/* 월패드 키오스크(§2-2) — 고정 와이드, 리플로우 없음. 제어 풀캔버스 + 우측 chat 드로어. */
:root { --wp-bg: #0f1115; --wp-fg: #e8eaed; --wp-accent: #4c8bf5; --wp-card: #1a1d24; --wp-warn: #f5a623; }
* { box-sizing: border-box; }
html, body, #root { height: 100%; margin: 0; }
body { background: var(--wp-bg); color: var(--wp-fg); font-family: system-ui, sans-serif; }

.wp-shell { display: flex; flex-direction: column; height: 100vh; min-width: 1024px; }
.wp-header { display: flex; align-items: center; gap: 16px; padding: 12px 24px; border-bottom: 1px solid #2a2e37; }
.wp-logo { font-weight: 700; font-size: 20px; }
.wp-time { font-variant-numeric: tabular-nums; opacity: .85; }
.wp-weather { opacity: .75; }
.wp-spacer { flex: 1; }
.wp-unassigned { background: color-mix(in srgb, var(--wp-warn) 18%, transparent); color: var(--wp-warn);
  border: 1px solid var(--wp-warn); border-radius: 999px; padding: 4px 12px; animation: wp-pulse 2s infinite; }
@keyframes wp-pulse { 0%,100% { opacity: 1; } 50% { opacity: .55; } }
.wp-chat-btn { background: var(--wp-accent); color: #fff; border: 0; border-radius: 10px; padding: 10px 18px; font-size: 16px; cursor: pointer; }

.wp-banner, .wp-toast { padding: 8px 24px; }
.wp-banner { background: #23262e; opacity: .8; }
.wp-toast { position: fixed; bottom: 24px; left: 50%; transform: translateX(-50%);
  background: #23262e; border: 1px solid #3a3e47; border-radius: 10px; padding: 12px 20px; z-index: 30; }

.wp-canvas { flex: 1; overflow: hidden; }
.wp-control { height: 100%; display: flex; flex-direction: column; padding: 20px 24px; }
.wp-space-tabs { display: flex; gap: 8px; flex-wrap: wrap; margin-bottom: 16px; }
.wp-space-tab { background: var(--wp-card); color: var(--wp-fg); border: 1px solid #2a2e37; border-radius: 10px; padding: 10px 18px; font-size: 16px; cursor: pointer; }
.wp-space-tab.active { border-color: var(--wp-accent); color: var(--wp-accent); }
.wp-device-grid { flex: 1; overflow-y: auto; display: grid; grid-template-columns: repeat(auto-fill, minmax(220px, 1fr)); gap: 16px; align-content: start; }
.wp-empty { opacity: .6; padding: 40px; }

/* 공유 DeviceCardView 클래스(.dev-card 등)는 @omnihub/ui 스타일 또는 아래 로컬 정의. */
.dev-card { background: var(--wp-card); border: 1px solid #2a2e37; border-radius: 14px; padding: 16px; }
.dev-card.on { border-color: var(--wp-accent); }
.dev-card.unknown { opacity: .5; }
.dev-card-top { display: flex; justify-content: space-between; align-items: center; gap: 12px; }
.dev-label { font-size: 17px; font-weight: 600; }
.dev-toggle { border: 1px solid #3a3e47; background: #23262e; color: var(--wp-fg); border-radius: 8px; padding: 8px 16px; cursor: pointer; }
.dev-toggle.on { background: var(--wp-accent); color: #fff; border-color: var(--wp-accent); }
.dev-tag { font-size: 13px; opacity: .6; }
.dev-readout { display: flex; align-items: center; gap: 8px; margin-top: 10px; font-size: 14px; }
.dev-readout-label { opacity: .65; min-width: 40px; }
.dev-level { flex: 1; height: 6px; background: #2a2e37; border-radius: 3px; overflow: hidden; }
.dev-level-bar { height: 100%; background: var(--wp-accent); }
.dev-meta { margin-top: 8px; font-size: 12px; opacity: .5; }

/* chat 드로어 — 우측 슬라이드 오버레이(§2-1) */
.wp-drawer-scrim { position: fixed; inset: 0; background: rgba(0,0,0,.4); z-index: 40; }
.wp-drawer { position: fixed; top: 0; right: 0; height: 100vh; width: 420px; z-index: 41;
  background: #14171d; border-left: 1px solid #2a2e37; display: flex; flex-direction: column;
  animation: wp-slide-in .18s ease-out; }
@keyframes wp-slide-in { from { transform: translateX(100%); } to { transform: translateX(0); } }
.wp-drawer-head { display: flex; justify-content: space-between; align-items: center; padding: 16px 20px; border-bottom: 1px solid #2a2e37; font-weight: 600; }
.wp-drawer-close { background: none; border: 0; color: var(--wp-fg); font-size: 20px; cursor: pointer; }

.wp-auth { padding: 20px; display: flex; flex-direction: column; gap: 12px; }
.wp-auth-label { opacity: .7; font-size: 14px; }
.wp-member-list { display: flex; flex-wrap: wrap; gap: 8px; }
.wp-member { background: var(--wp-card); color: var(--wp-fg); border: 1px solid #2a2e37; border-radius: 10px; padding: 10px 16px; font-size: 16px; cursor: pointer; }
.wp-member.active { border-color: var(--wp-accent); color: var(--wp-accent); }
.wp-pin { font-size: 22px; letter-spacing: 8px; text-align: center; padding: 12px; border-radius: 10px; border: 1px solid #2a2e37; background: var(--wp-card); color: var(--wp-fg); }
.wp-pin-submit { background: var(--wp-accent); color: #fff; border: 0; border-radius: 10px; padding: 12px; font-size: 16px; cursor: pointer; }
.wp-pin-submit:disabled { opacity: .5; cursor: default; }
.wp-auth-error { color: #f5736a; font-size: 14px; }

/* 공유 chat 프리미티브 클래스(.chat-stream 등) */
.chat-stream { flex: 1; overflow-y: auto; padding: 16px 20px; display: flex; flex-direction: column; gap: 10px; }
.chat-hint { opacity: .5; }
.chat-bubble { max-width: 85%; padding: 10px 14px; border-radius: 12px; line-height: 1.5; white-space: pre-wrap; }
.chat-bubble.user { align-self: flex-end; background: var(--wp-accent); color: #fff; }
.chat-bubble.assistant { align-self: flex-start; background: var(--wp-card); }
.chat-typing { opacity: .6; }
.chat-input { display: flex; gap: 8px; padding: 16px 20px; border-top: 1px solid #2a2e37; }
.chat-input input { flex: 1; padding: 12px; border-radius: 10px; border: 1px solid #2a2e37; background: var(--wp-card); color: var(--wp-fg); font-size: 16px; }
.chat-input button { background: var(--wp-accent); color: #fff; border: 0; border-radius: 10px; padding: 0 18px; cursor: pointer; }
.chat-input button:disabled { opacity: .5; cursor: default; }
```

> **참고:** `@omnihub/ui`에 공유 스타일(`styles/*.css`)이 도입돼 있으면(§11-11 디자인 토큰) `.dev-card`·`.chat-*` 로컬 정의 대신 `import '@omnihub/ui/styles/...'`로 대체한다. 현재 패키지엔 styles 디렉터리가 없으므로 로컬 정의로 시작하고, 토큰 패키지화는 후속.

- [ ] **Step 2: 타입체크 + 빌드 + dev 런타임 확인**

Run: `cd frontend/wallpad && npx tsc --noEmit && npx vite build`
Expected: PASS.

Run: `cd frontend/wallpad && npx vite` → 브라우저 `http://localhost:5173/wallpad/` 접속(게이트웨이 `localhost:8080` 가동 전제).
Expected: 헤더·공간 탭·기기 그리드 렌더, [💬 대화] → 이름 피커. (인증된 happy-path live 검증은 게이트웨이·시드 자격 필요 — web과 동일하게 dev 시드 부재 시 계약 대조로 갈음.)

- [ ] **Step 3: 커밋**

```bash
cd /Users/wempi/Documents/nextomnihome
git add frontend/wallpad/src/app.css
git commit -F - <<'EOF'
feat(wallpad): 키오스크 레이아웃 + 드로어 슬라이드 스타일 (§2-2)

고정 와이드(≥1024px·리플로우 없음) 제어 풀캔버스 + 우측 chat 드로어
슬라이드. 공유 DeviceCardView/chat 프리미티브 클래스 로컬 정의(토큰
패키지화는 후속). dev 런타임 렌더 확인.

Co-Authored-By: Claude Opus 4.8 (1M context) <noreply@anthropic.com>
EOF
```

---

## Self-Review

**Spec coverage(§2 정합 정정 + §2~§4 설계):**
- §2-B 공유 위젯 추출 → Task 1·2 ✅ · §2-C WS 코어 → Task 3·5·8 ✅ · §2-D canon ko → Task 1 ✅ · §2-E 평면도 = post-MVP 명시(범위 밖, Task 7 노트) ✅
- §2-1 제어 풀캔버스 → Task 7 ✅ · chat 드로어 상태머신 → Task 8·9 ✅ · 헤더·미할당 배지·커미셔닝 토스트 → Task 6 ✅
- 토큰 부트스트랩 = Gateway 네트워크-게이트 브로커(백엔드 라우트 + 프런트) → Task 4 ✅ · device-baseline WS(client 토큰 in-band) → Task 5 ✅ · §2.9 PIN 위임 → Task 8 ✅ · §9-A 관리/critical 제외 → 설계상 surface 부재(구현할 것 없음, prototype FamilyState 삭제 Task 6) ✅
- A(cl 키)·device_state cl → 공유 store·router가 `node:ep:cl:attr` 사용(Task 1·3) ✅

**Placeholder scan:** Task 8의 `chatSession.ts` 첫 코드블록에 의도적 placeholder(`bearer()`·`apiPost` 잔재)가 있고 **바로 아래 최종형 코드블록 + 지시문으로 대체**를 명시했다 — 실행자는 최종형으로 작성. 그 외 모든 step은 실제 코드.

**Type consistency:** `DeviceCardModel`(Task1) = wallpad `WallpadDevice`(app.tsx) 동일 5필드 · `WSRouter`(Task3) = Task5·8 반환형 일치 · `createDeviceStore.optimistic(node,ep,cl,attr,val,ms,cb)`·`applyServer(node,ep,cl,attr,val)` = deviceStore.ts 실 시그니처 일치 · `onChat/sendChat/sendControl` = wsRouter 계약 일치 · chat-auth 응답 `{token,scope}`·members `{members:[{id,name}]}` = gateway 소스 대조 완료.

**배포 검증(구현 중 실측):** 브로커 네트워크 게이트는 Gateway가 **실 클라이언트 IP**를 봐야 동작한다 — Tyk ingress가 `X-Forwarded-For`에 실 IP를 싣는지 실측(아니면 게이트를 **Tyk IP allowlist**로 이전). `WALLPAD_S2S_SECRET`을 gateway 컨테이너 env에 추가(현재 auth-server seed env에만 존재)·`WALLPAD_BOOTSTRAP_TRUSTED_CIDR` 배포값 설정. (설계 결정은 확정 — `auth.md §2.1` 브로커 노트.)

---

## 실행 순서 메모

Phase 0(Task 1→2→3)은 web 회귀 위험이 있으니 각 Task 후 web `tsc+build` 게이트를 반드시 통과시킨다. Phase 1~3의 app.tsx 전체 빌드는 **Task 6→7→9가 상호 의존**(app.tsx가 ControlCanvas·ChatDrawer import)하므로 Task 9 Step 2에서 일괄 게이트한다 — subagent-driven 실행 시 Task 6·7·8·9를 한 리뷰 묶음으로 다루는 걸 권장.
