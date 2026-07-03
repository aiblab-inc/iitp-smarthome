// 좌측 chat 스파인(§11-6). 상태·WS 는 여기 소유, 표시/입력은 @omnihub/ui 공유 프리미티브(§2-B 추출).
// 인라인 액션 카드(§11-6 ④): agent 가 done 프레임에 device_refs/suggestions 를 동봉하면 텍스트 직후
// DeviceControlCard(=DeviceCardView, 전역 store controlled)·SuggestionCard 를 렌더한다. 카드 배선(store·
// REST)은 앱이 소유(§436) — ChatLog 는 renderCards 슬롯만 제공.
import { useEffect, useRef, useState } from 'react';
import {
  ChatLog, ChatComposer, SuggestionCard, useDeviceStore,
  type ChatEntry, type WSChatMsg, type InlineCard,
} from '@omnihub/ui';
import { useWS } from '../WSContext';
import { apiGet, apiPost } from '../api';
import { DeviceCard, type AssignedDevice } from './DeviceCard';
import { SessionDrawer } from './SessionDrawer';

// 세션 영속(§11-6 항목5 · D29): SESSION_ID 를 localStorage 에 지속해 새로고침 시 같은 thread 재개.
// 구 "로드마다 랜덤 UUID"(웹 세션 재개 불가) 폐기 — [새 대화] 로만 명시적 신규 세션 발급.
const SESSION_KEY = 'omnihub.chat.session';
function loadSessionId(): string {
  try {
    const v = localStorage.getItem(SESSION_KEY);
    if (v) return v;
  } catch { /* localStorage 불가 환경 — 휘발 세션으로 폴백 */ }
  const id = `web-${crypto.randomUUID()}`;
  try { localStorage.setItem(SESSION_KEY, id); } catch { /* ignore */ }
  return id;
}

interface UnassignedItem { node_id: string; metadata?: { info?: { product_name?: string }; endpoints?: { ep: number; device_type: number }[] } }

// device_ref({node_id,ep}) → 카드 모델 enrichment. 미해결(미등록·stale)이면 fallback — 상태/제어는
// 전역 store(node:ep:cl:attr)가 구동하므로 label/device_type 만 비는 것이라 카드는 정상 동작한다.
function fallbackModel(node_id: string, ep: number): AssignedDevice {
  return { node_id, endpoint_id: ep, label: '', space_id: '', device_type: 0 };
}

export function ChatPane() {
  const ws = useWS();
  const states = useDeviceStore(ws.store);
  const [entries, setEntries] = useState<ChatEntry[]>([]);
  const [busy, setBusy] = useState(false);
  const [stickSignal, setStickSignal] = useState(0);
  const pendingId = useRef<string | null>(null);
  // pending 스트림의 소유 세션. gateway WS 의 req_id 는 연결 단위(main.go:2075 — 매 메시지 동일)라
  // 프레임 단위 상관에 못 쓴다. 대신 소유 세션으로 검증: 세션 전환 후 도착한 이전 스트림 프레임을 드랍한다.
  const pendingSession = useRef<string | null>(null);

  // 세션 영속·이력·목록(§11-6 항목5 · D29).
  const [sessionId, setSessionId] = useState<string>(loadSessionId);
  const [drawerOpen, setDrawerOpen] = useState(false);
  const [sessionRefresh, setSessionRefresh] = useState(0); // 드로어 목록 재조회 트리거(대화 종료 후 preview 갱신)

  // device_ref enrichment 맵(node:ep→모델). label/type 표시용이라 1회 fetch(라이브 동기 불요 — 상태는 store).
  const [deviceMap, setDeviceMap] = useState<Map<string, AssignedDevice>>(new Map());
  // 제안 카드 처리 상태(id별): 진행 중 busy·완료 결과(수락/거절).
  const [sugBusy, setSugBusy] = useState<Set<string>>(new Set());
  const [sugResolved, setSugResolved] = useState<Map<string, 'accepted' | 'rejected'>>(new Map());

  useEffect(() => {
    apiGet<{ assigned: AssignedDevice[]; unassigned: UnassignedItem[] }>('/api/devices')
      .then((d) => {
        const m = new Map<string, AssignedDevice>();
        for (const a of d.assigned ?? []) m.set(`${a.node_id}:${a.endpoint_id}`, a);
        for (const u of d.unassigned ?? []) {
          const ep = u.metadata?.endpoints?.[0]?.ep ?? 1;
          m.set(`${u.node_id}:${ep}`, { node_id: u.node_id, endpoint_id: ep, label: u.metadata?.info?.product_name || u.node_id, space_id: '', device_type: u.metadata?.endpoints?.[0]?.device_type ?? 0 });
        }
        setDeviceMap(m);
      })
      .catch(() => {});
  }, []);

  // 이력 복원(§11-6 항목5 · D29): 세션 마운트·전환 시 GET /api/chat/history 로 텍스트 버블 하이드레이트.
  // 세션 전환은 in-flight 스트림도 종결(pendingId/busy 리셋) — 다른 세션 버블로 토큰이 새지 않게.
  // 과거 턴 인라인 카드는 라이브 done 프레임 산물이라 복원하지 않는다(스코프 밖, live-bound 원칙).
  useEffect(() => {
    let alive = true;
    pendingId.current = null;
    pendingSession.current = null;
    setBusy(false);
    apiGet<{ role: 'user' | 'assistant'; content: string; ts: string }[]>(
      `/api/chat/history?session_id=${encodeURIComponent(sessionId)}`,
    )
      .then((msgs) => {
        if (!alive) return;
        setEntries((msgs ?? []).map((m, i) => ({ id: `h-${sessionId}-${i}`, role: m.role, content: m.content })));
        setStickSignal((n) => n + 1);
      })
      .catch(() => { if (alive) setEntries([]); });
    return () => { alive = false; };
  }, [sessionId]);

  useEffect(() => {
    return ws.onChat((msg: WSChatMsg) => {
      const id = pendingId.current;
      if (!id) return;
      // 소유 세션 검증 — 세션 전환 후 남은 이전 스트림 프레임이 새 세션 버블에 섞이지 않게 드랍.
      if (pendingSession.current !== sessionId) return;
      if (msg.error) {
        setEntries((p) => p.map((e) => (e.id === id ? { ...e, content: msg.error!, pending: false } : e)));
        setBusy(false); pendingId.current = null; return;
      }
      if (msg.token) setEntries((p) => p.map((e) => (e.id === id ? { ...e, content: e.content + msg.token } : e)));
      if (msg.done) {
        // §11-6 ④: done 프레임의 device_refs/suggestions → 텍스트 직후 인라인 카드로 부착.
        const cards: InlineCard[] = [
          ...(msg.device_refs ?? []).map((r) => ({ kind: 'device' as const, node_id: r.node_id, ep: r.ep })),
          ...(msg.suggestions ?? []).map((s) => ({ kind: 'suggestion' as const, id: s.id, text: s.text })),
        ];
        setEntries((p) => p.map((e) => (e.id === id ? { ...e, pending: false, cards: cards.length ? cards : undefined } : e)));
        setBusy(false); pendingId.current = null;
        setSessionRefresh((n) => n + 1); // 드로어 목록 preview·순서 갱신(대화 종료 반영)
      }
    });
  }, [ws, sessionId]);

  const send = (text: string) => {
    const uid = `u-${Date.now()}`;
    const aid = `a-${Date.now()}`;
    setEntries((p) => [...p, { id: uid, role: 'user', content: text }, { id: aid, role: 'assistant', content: '', pending: true }]);
    setStickSignal((n) => n + 1);
    pendingId.current = aid;
    pendingSession.current = sessionId;
    setBusy(true);
    ws.sendChat(text, sessionId);
  };

  // [새 대화]: 신규 UUID 발급·영속 → 세션 전환(이력 복원 effect 가 빈 화면으로 초기화).
  const newSession = () => {
    const id = `web-${crypto.randomUUID()}`;
    try { localStorage.setItem(SESSION_KEY, id); } catch { /* ignore */ }
    setSessionId(id);
    setDrawerOpen(false);
  };

  // 드로어에서 과거 세션 선택 → 전환·영속(이력 복원 effect 가 해당 세션 로드).
  const selectSession = (id: string) => {
    try { localStorage.setItem(SESSION_KEY, id); } catch { /* ignore */ }
    setSessionId(id);
  };

  // 인라인 기기 카드 직접 토글 = (가) 직접 조작 경로(§11-6 ②): 낙관 선반영→타임아웃 롤백 + sendControl.
  // DevicePane 과 동일 store 인스턴스라 패널·스크롤백 카드가 동시에 갱신된다(§11-6 ③ live-bound).
  const onToggle = (d: AssignedDevice, on: boolean) => {
    ws.store.optimistic(d.node_id, d.endpoint_id, 6, 'onOff', on ? 1 : 0, 2000, () => {});
    ws.sendControl({ node_id: d.node_id, ep: d.endpoint_id, cl: 6, command: on ? 'on' : 'off' });
  };

  // 제안 수락/거절 = REST(§11-6 ④). 처리 후 카드에 결과 표기(resolved).
  const resolveSuggestion = async (sugId: string, action: 'approve' | 'reject') => {
    setSugBusy((s) => new Set(s).add(sugId));
    try {
      await apiPost(`/api/automation/suggestions/${sugId}/${action}`, {});
      setSugResolved((m) => new Map(m).set(sugId, action === 'approve' ? 'accepted' : 'rejected'));
    } catch {
      /* 실패 시 결과 미표기 → 사용자가 재시도 가능(버튼 유지) */
    } finally {
      setSugBusy((s) => { const n = new Set(s); n.delete(sugId); return n; });
    }
  };

  const renderCards = (cards: InlineCard[], entryId: string) =>
    cards.map((c, i) => {
      if (c.kind === 'device') {
        const d = deviceMap.get(`${c.node_id}:${c.ep}`) ?? fallbackModel(c.node_id, c.ep);
        return <DeviceCard key={`${entryId}-d-${i}`} device={d} states={states} onToggle={onToggle} />;
      }
      return (
        <SuggestionCard
          key={`${entryId}-s-${c.id}`}
          text={c.text}
          busy={sugBusy.has(c.id)}
          resolved={sugResolved.get(c.id)}
          onAccept={() => void resolveSuggestion(c.id, 'approve')}
          onReject={() => void resolveSuggestion(c.id, 'reject')}
        />
      );
    });

  return (
    <div className="chat-pane">
      <div className="pane-head">
        <div className="pane-head-left">
          <button className="pane-btn" onClick={() => setDrawerOpen(true)} aria-label="대화 이력">☰</button>
          <span className="pane-title">대화</span>
        </div>
        <button className="pane-btn" onClick={newSession}>새 대화</button>
      </div>
      <ChatLog entries={entries} emptyHint='무엇이든 물어보거나 명령해 보세요. 예) "거실 불 켜줘"' stickSignal={stickSignal} renderCards={renderCards} />
      <ChatComposer disabled={!ws.connected || busy} placeholder={ws.connected ? '메시지 입력…' : '연결 중…'} onSend={send} />
      {drawerOpen && (
        <SessionDrawer
          currentSessionId={sessionId}
          onSelect={selectSession}
          onClose={() => setDrawerOpen(false)}
          refreshSignal={sessionRefresh}
        />
      )}
    </div>
  );
}
