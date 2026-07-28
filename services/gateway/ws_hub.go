package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	pbAgent "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/agent"
	pbMatter "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/matter"
	pbTypes "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/types"

	"github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/shared-go/logger"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/redis/go-redis/v9"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/types/known/structpb"
)

var upgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool {
		return true // Allow all origins for local development
	},
}

// WebSocket in-band OTT 핸드셰이크 파라미터 (auth.md §2.1, svc-gateway.md §143-153).
// keyless 연결 후 첫 in-band 메시지로 OTT를 검증하고, ~15분 창마다 재인증한다.
// 테스트가 동시에 오버라이드하므로 atomic 접근(핸들러 읽기 ↔ 테스트 쓰기 race-free).
var (
	wsAuthDeadlineNs atomic.Int64 // 첫 auth 메시지 데드라인 (ns, ③)
	wsReAuthWindowNs atomic.Int64 // 주기 재인증 창 (ns, ⑤)
	wsMaxUnauthConns atomic.Int64 // 미인증 동시연결 상한 (③)
	wsSendBufferN    atomic.Int64 // 연결당 송신 버퍼 크기 (§172)
)

const wsOTTVerifyTimeout = 2 * time.Second // OTT verify S2S 타임아웃 (svc-gateway.md §277)

func init() {
	wsAuthDeadlineNs.Store(int64(5 * time.Second))
	wsReAuthWindowNs.Store(int64(15 * time.Minute))
	wsMaxUnauthConns.Store(64)
	wsSendBufferN.Store(64)
}

// pendingAuthWSConns counts upgraded-but-not-yet-authenticated sockets (atomic).
var pendingAuthWSConns atomic.Int64

// errWSClosed 는 SafeWebSocket 버퍼가 가득 찬(느린 클라) 연결을 종료할 때 producer 에게 반환된다
// (backpressure §172 — 단일 writer writePump 는 conn.WriteMessage 를 독점, producer 는 enqueue 만).
var errWSClosed = errors.New("websocket connection closing")

type SafeWebSocket struct {
	ws        *websocket.Conn
	send      chan wsFrame
	done      chan struct{}
	closeOnce sync.Once
	userID    string // 인증된 세션 user_id (ws_active refcount·toast 타깃)
}

func NewSafeWebSocket(ws *websocket.Conn) *SafeWebSocket {
	sw := &SafeWebSocket{
		ws:   ws,
		send: make(chan wsFrame, int(wsSendBufferN.Load())),
		done: make(chan struct{}),
	}
	go sw.writePump()
	return sw
}

// WriteMessage enqueues a frame for the single writer goroutine. 논블로킹:
// 버퍼가 가득 차면(느린 클라) 연결을 종료하고 errWSClosed를 반환한다(producer 비블로킹).
func (sw *SafeWebSocket) WriteMessage(messageType int, data []byte) error {
	select {
	case sw.send <- wsFrame{mtype: messageType, data: data}:
		return nil
	case <-sw.done:
		return errWSClosed
	default:
		sw.shutdown() // 버퍼 만석 = 느린 소비자 → 연결 격리 종료 (backpressure)
		return errWSClosed
	}
}

// WriteMessageBlocking enqueues a frame, waiting for buffer space instead of killing the
// connection. 일회성 대량 송신(sync 스냅샷) 전용 — D30 M1 백필로 기기당 attr 이 44~122개
// (전체 ~1000+ 프레임)가 되면서, 논블로킹 enqueue 는 CPU 루프가 writePump 배수 속도를 앞질러
// 버퍼(64)를 즉시 만석시키고 backpressure 가드가 연결을 죽였다(웹 "연결 중" 무한 루프 실측).
// 브로드캐스트 경로는 느린-클라 격리를 위해 논블로킹 WriteMessage 를 유지한다.
func (sw *SafeWebSocket) WriteMessageBlocking(messageType int, data []byte) error {
	t := time.NewTimer(10 * time.Second)
	defer t.Stop()
	select {
	case sw.send <- wsFrame{mtype: messageType, data: data}:
		return nil
	case <-sw.done:
		return errWSClosed
	case <-t.C:
		sw.shutdown() // 10s 동안 버퍼 자리가 안 나는 클라 = 실질 사망 → 기존 backpressure 와 동일 격리
		return errWSClosed
	}
}

// writePump is the ONLY goroutine that calls conn.WriteMessage (연결당 1개).
func (sw *SafeWebSocket) writePump() {
	defer sw.ws.Close()
	for {
		select {
		case f := <-sw.send:
			if err := sw.ws.WriteMessage(f.mtype, f.data); err != nil {
				return
			}
			if f.mtype == websocket.CloseMessage {
				return // close 프레임 송신 후 종료
			}
		case <-sw.done:
			// 종료 신호 — 버퍼에 남은 프레임(예: close)을 비블로킹 송신 후 종료.
			for {
				select {
				case f := <-sw.send:
					_ = sw.ws.WriteMessage(f.mtype, f.data)
				default:
					return
				}
			}
		}
	}
}

func (sw *SafeWebSocket) shutdown() {
	sw.closeOnce.Do(func() { close(sw.done) })
}

func (sw *SafeWebSocket) Close() error {
	sw.shutdown() // writePump가 defer로 실제 conn.Close 수행
	return nil
}

func (sw *SafeWebSocket) RemoteAddr() net.Addr {
	return sw.ws.RemoteAddr()
}

// closeWS sends a Close control frame (so the client re-auths instead of blind-reconnecting,
// the post-hijack analog of §277 "403 후 종료") then closes the socket.
func closeWS(ws *SafeWebSocket, code int, reason string) {
	_ = ws.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(code, reason))
	_ = ws.Close()
}

// registerWSClient adds a connection. ws.userID must be set. 첫 연결(0→1)에서 ws_active SET + 전환 발행.
func registerWSClient(ws *SafeWebSocket) {
	wsClientsMu.Lock()
	wsClients[ws] = struct{}{}
	first := false
	if ws.userID != "" {
		conns := wsUserConns[ws.userID]
		if conns == nil {
			conns = make(map[*SafeWebSocket]struct{})
			wsUserConns[ws.userID] = conns
		}
		first = len(conns) == 0
		conns[ws] = struct{}{}
	}
	wsClientsMu.Unlock()
	if first {
		setWSActive(ws.userID, true) // 0→1 전환
	}
}

// unregisterWSClient removes a connection. 마지막 종료(1→0)에서 ws_active DEL + 전환 발행.
func unregisterWSClient(ws *SafeWebSocket) {
	wsClientsMu.Lock()
	delete(wsClients, ws)
	last := false
	if ws.userID != "" {
		if conns := wsUserConns[ws.userID]; conns != nil {
			delete(conns, ws)
			if len(conns) == 0 {
				delete(wsUserConns, ws.userID)
				last = true
			}
		}
	}
	wsClientsMu.Unlock()
	if last {
		setWSActive(ws.userID, false) // 1→0 전환
	}
}

// pushToUser writes a message to all of a user's active connections (toast 타깃 전달).
func pushToUser(userID string, data []byte) {
	wsClientsMu.Lock()
	defer wsClientsMu.Unlock()
	for ws := range wsUserConns[userID] {
		_ = ws.WriteMessage(websocket.TextMessage, data)
	}
}

// activeUserIDs returns the set of users with ≥1 active connection (ws_active TTL refresh).
func activeUserIDs() []string {
	wsClientsMu.Lock()
	defer wsClientsMu.Unlock()
	ids := make([]string, 0, len(wsUserConns))
	for uid := range wsUserConns {
		ids = append(ids, uid)
	}
	return ids
}

func broadcastToAll(data []byte) {
	wsClientsMu.Lock()
	defer wsClientsMu.Unlock()
	for ws := range wsClients {
		_ = ws.WriteMessage(websocket.TextMessage, data)
	}
}

func marshalDeviceState(msg DeviceStateMsg) []byte {
	b, _ := json.Marshal(msg)
	return b
}

func broadcastDeviceState(msg DeviceStateMsg) {
	broadcastToAll(marshalDeviceState(msg))
}

func sendDeviceState(ws *SafeWebSocket, msg DeviceStateMsg) {
	// sync 스냅샷 전용 — 블로킹 enqueue(위 WriteMessageBlocking 주석). 호출자는 sync 고루틴뿐이라
	// 대기해도 read/브로드캐스트 경로는 막히지 않고, writePump 가 계속 소켓으로 배수한다.
	_ = ws.WriteMessageBlocking(websocket.TextMessage, marshalDeviceState(msg))
}

// parseRedisValue converts a Redis hash field string value to a typed Go value.
// Used in the sync path where values are stored as plain strings.
func parseRedisValue(raw string) any {
	if raw == "true" {
		return int32(1)
	}
	if raw == "false" {
		return int32(0)
	}
	if i, err := strconv.ParseInt(raw, 10, 32); err == nil {
		return int32(i)
	}
	if f, err := strconv.ParseFloat(raw, 64); err == nil {
		return f
	}
	// 문자열 attr(라벨·버전 등)은 raw 그대로 전달 — live 경로(AttributeChangedEvent_StringVal)와 정합.
	// 과거 nil 반환은 sync 스냅샷에서만 string attr 를 null 로 떨궈 live 와 불일치했다.
	return raw
}

// handleWebSocket manages high-concurrency client connection, S2S handshake, and gRPC Chat streaming.
func (s *GatewayServer) handleWebSocket(w http.ResponseWriter, r *http.Request) {
	// Self-heal: If Sec-WebSocket-Key is present but Connection/Upgrade headers are dropped by Tyk, restore them (R12/R25 Resilience)
	if r.Header.Get("Sec-WebSocket-Key") != "" {
		if r.Header.Get("Connection") == "" {
			r.Header.Set("Connection", "Upgrade")
		}
		if r.Header.Get("Upgrade") == "" {
			r.Header.Set("Upgrade", "websocket")
		}
	}

	// Trace IDs from Tyk-injected headers (issued even on keyless routes; read before upgrade).
	requestID := r.Header.Get("X-Request-Id")
	correlationID := r.Header.Get("X-Correlation-Id")
	if requestID == "" {
		requestID = "req-local-" + uuid.NewString()[:18]
	}
	if correlationID == "" {
		correlationID = requestID
	}
	connLog := logger.WithTrace(log, requestID, correlationID)

	// 연결은 keyless로 열고, 인증은 연결 후 in-band OTT로 한다 (auth.md §2.1 — URL에 비밀 0).
	wsConn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		connLog.Error("WebSocket upgrade failed", "err", err)
		return
	}
	ws := NewSafeWebSocket(wsConn)

	var userID, userName string
	var userScopes []string
	var isWallpad bool // 월패드 baseline 기기 세션 여부 ([B]) — chat 게이트에 사용

	// 미인증 동시연결 상한 (③ — 미인증 소켓 자원 소모 방어)
	if n := pendingAuthWSConns.Add(1); n > wsMaxUnauthConns.Load() {
		pendingAuthWSConns.Add(-1)
		connLog.Warn("WebSocket rejected — too many unauthenticated connections", "pending", n)
		closeWS(ws, websocket.ClosePolicyViolation, "too many unauthenticated connections")
		return
	}
	pendingReleased := false
	releasePending := func() {
		if !pendingReleased {
			pendingReleased = true
			pendingAuthWSConns.Add(-1)
		}
	}
	defer releasePending() // close-before-auth 백스톱

	// 첫 in-band auth 메시지 (③ 5초 데드라인) → OTT verify (④ 2초 타임아웃, svc-gateway.md §277)
	_ = wsConn.SetReadDeadline(time.Now().Add(time.Duration(wsAuthDeadlineNs.Load())))
	_, msgBytes, rerr := wsConn.ReadMessage()
	if rerr != nil {
		connLog.Warn("WebSocket auth deadline/read error before authentication", "err", rerr)
		closeWS(ws, websocket.ClosePolicyViolation, "auth required")
		return
	}
	var authReq WSRequest
	if jerr := json.Unmarshal(msgBytes, &authReq); jerr != nil || authReq.Type != "auth" || authReq.Token == "" {
		connLog.Warn("WebSocket first message is not a valid auth message")
		closeWS(ws, websocket.ClosePolicyViolation, "first message must be {type:auth,token}")
		return
	}
	// upgrade 이후엔 r.Context() 사용 금지(hijack됨) — trace를 새 background ctx에 실어 S2S relay 보존.
	vctx := logger.ContextWithTrace(context.Background(), requestID, correlationID)
	vctx, vcancel := context.WithTimeout(vctx, wsOTTVerifyTimeout)
	sess, verr := s.resolveWSToken(vctx, authReq.Token)
	vcancel()
	if verr != nil {
		connLog.Warn("WebSocket token verification failed", "err", verr)
		closeWS(ws, websocket.ClosePolicyViolation, "invalid or expired token")
		return
	}
	userID, userName, userScopes, isWallpad = sess.id, sess.name, sess.scopes, sess.isWallpad
	releasePending()                                                                   // 인증 완료 — 미인증 카운트 해제
	_ = wsConn.SetReadDeadline(time.Now().Add(time.Duration(wsReAuthWindowNs.Load()))) // ⑤ 재인증 창

	// Proactively trigger profile caching — 실사용자만. 월패드 기기 세션(id=client_id)은
	// aib-auth 프로필이 없으므로 prefetch를 건너뛴다([B]).
	if !isWallpad {
		go func() {
			if s.s2sClient != nil {
				_, _ = s.s2sClient.GetUserProfile(context.Background(), userID)
			}
		}()
	}

	ws.userID = userID
	registerWSClient(ws)
	defer func() {
		unregisterWSClient(ws)
		ws.Close()
	}()
	connLog.Info("WebSocket client connected", "addr", ws.RemoteAddr().String(), "user_id", userID)

	user := &pbTypes.User{
		Id:     userID,
		Name:   userName,
		Scopes: userScopes,
	}

	// 연결 수명 ctx — WS 종료 시 in-flight Chat 스트림을 자동 취소한다(orphan 방지, svc-gateway.md §170-171).
	connCtx, connCancel := context.WithCancel(context.Background())
	defer connCancel()

	// Dynamic cancellation helper to terminate previous active LLM stream on next incoming chat message (concurrency guard)
	var cancelPrevStream context.CancelFunc
	defer func() {
		if cancelPrevStream != nil {
			cancelPrevStream()
		}
	}()

	for {
		_, msgBytes, err := wsConn.ReadMessage()
		if err != nil {
			connLog.Info("WebSocket client disconnected", "err", err)
			break
		}

		var req WSRequest
		if err := json.Unmarshal(msgBytes, &req); err != nil {
			connLog.Error("Invalid WebSocket JSON", "err", err)
			s.sendWSError(ws, "invalid_json", "Invalid JSON format received")
			continue
		}

		// 주기 재인증 (⑤): 동일 세션의 새 OTT로 name·scopes·신선도 갱신, 재인증 창 연장.
		// 다른 메시지는 데드라인을 갱신하지 않으므로 창 만료 시 read timeout으로 close된다.
		if req.Type == "auth" {
			vctx := logger.ContextWithTrace(context.Background(), requestID, correlationID)
			vctx, vcancel := context.WithTimeout(vctx, wsOTTVerifyTimeout)
			sess, verr := s.resolveWSToken(vctx, req.Token)
			vcancel()
			if verr != nil {
				connLog.Warn("WebSocket re-auth verification failed", "err", verr)
				closeWS(ws, websocket.ClosePolicyViolation, "re-auth failed")
				return
			}
			// 동일 세션 보장 — 신원 교체는 거부 (ws_active refcount 정합). 월패드 baseline→PIN-chat
			// 승급(기기 세션→실사용자, §2.1 ⑤)은 id가 바뀌므로 여기서 close된다 → 월패드는 새 OTT로
			// 재연결한다. 전환(transition) 대신 재연결로 처리(승급 흐름의 OTT 출처 #4 미구현 — seam).
			if sess.id != userID {
				connLog.Warn("WebSocket re-auth user_id mismatch", "bound", userID, "got", sess.id)
				closeWS(ws, websocket.ClosePolicyViolation, "re-auth identity mismatch")
				return
			}
			userName, userScopes, isWallpad = sess.name, sess.scopes, sess.isWallpad
			user = &pbTypes.User{Id: userID, Name: userName, Scopes: userScopes}
			_ = wsConn.SetReadDeadline(time.Now().Add(time.Duration(wsReAuthWindowNs.Load())))
			connLog.Debug("WebSocket re-authenticated", "user_id", userID)
			continue
		}

		if req.SessionID == "" {
			req.SessionID = "sess-default-ws"
		}

		// PII 보호: 메시지 본문(chat 내용)은 로깅하지 않는다 — type·길이 메타데이터만(logging.md §5-1).
		connLog.Debug("WebSocket message received", "session_id", req.SessionID, "type", req.Type, "msg_len", len(req.Message))

		// Sync: send current device state snapshot to this client only
		if req.Type == "sync" {
			go s.handleSync(ws)
			continue
		}

		// Route control commands directly to Matter, bypassing LLM
		if req.Type == "control" {
			params, _ := structpb.NewStruct(req.Value)
			ctrlReq := &pbMatter.InvokeCommandRequest{
				NodeId:  req.NodeID,
				Ep:      req.EP,
				Cl:      req.CL,
				Command: req.Command,
				Params:  params,
			}
			ctrlCtx, ctrlCancel := context.WithTimeout(context.Background(), 10*time.Second)
			md := metadata.Pairs(
				"caller", "user", // 수동 제어 — caller=user (D21-11, REST control과 동일)
				"x-request-id", requestID,
				"x-correlation-id", correlationID,
			)
			ctrlCtx = metadata.NewOutgoingContext(ctrlCtx, md)
			resp, err := s.matterClient.InvokeCommand(ctrlCtx, ctrlReq)
			ctrlCancel()
			var result map[string]any
			if err != nil {
				connLog.Error("Matter InvokeCommand failed", "err", err)
				result = map[string]any{"ok": false, "error": err.Error()}
			} else {
				result = map[string]any{"ok": resp.Ok, "error": resp.Error}
			}
			b, _ := json.Marshal(result)
			_ = ws.WriteMessage(websocket.TextMessage, b)
			continue
		}

		// 월패드 baseline 기기 세션은 보기(sync)·제어(control)만 허용하고 chat은 거부한다([B]).
		// chat은 사용자 PIN 위임(§2.9)으로 실사용자 신원을 바인딩해야 한다(§2.1) — 기기 신원으로
		// LLM 도구를 호출하면 PIN 없는 resident 권한 우회가 된다. PIN 승급(OTT 재인증) 전까지 차단.
		if isWallpad {
			s.sendWSError(ws, "pin_required", "채팅은 사용자 PIN 인증이 필요합니다 (월패드 기기 세션)")
			continue
		}

		// 1. Concurrency control: Safely cancel previous streaming call to prevent memory leak and token overlaps
		if cancelPrevStream != nil {
			connLog.Info("Cancelling previous active LLM stream to prevent concurrency collision and resource leaks", "session_id", req.SessionID)
			cancelPrevStream()
		}

		// 2. Spawn 60 seconds strict LLM Chat Streaming RPC timeout (D8).
		// connCtx 파생 — WS 종료 시 자동 취소(orphan 방지, §170-171).
		ctx, cancel := context.WithTimeout(connCtx, 60*time.Second)
		cancelPrevStream = cancel

		md := metadata.Pairs(
			"x-request-id", requestID,
			"x-correlation-id", correlationID,
		)
		ctx = metadata.NewOutgoingContext(ctx, md)

		chatReq := &pbAgent.ChatRequest{
			Message:   req.Message,
			User:      user,
			SessionId: req.SessionID,
		}

		stream, err := s.agentClient.Chat(ctx, chatReq)
		if err != nil {
			cancel()
			connLog.Error("Agent gRPC Chat call failed", "err", err)
			s.sendWSError(ws, "grpc_error", fmt.Sprintf("Failed to contact Agent: %v", err))
			continue
		}

		// Relay downstream gRPC Server Stream responses into safe websocket write channel
		go func(c context.CancelFunc, activeCtx context.Context) {
			defer c()
			for {
				select {
				case <-activeCtx.Done():
					connLog.Debug("gRPC Chat stream canceled externally or timed out")
					return
				default:
					resp, err := stream.Recv()
					if err == io.EOF {
						connLog.Debug("gRPC stream completed")
						return
					}
					if err != nil {
						// Only log error if not canceled by user
						if activeCtx.Err() == nil {
							connLog.Error("gRPC stream reading error", "err", err)
							s.sendWSError(ws, "stream_error", fmt.Sprintf("Error reading stream: %v", err))
						}
						return
					}

					var wsResp WSResponse
					wsResp.Type = "chat"
					wsResp.ReqID = resp.ReqId

					switch p := resp.Payload.(type) {
					case *pbAgent.ChatStreamResponse_Token:
						wsResp.Token = p.Token
					case *pbAgent.ChatStreamResponse_Done:
						wsResp.Done = p.Done
						// done 프레임 동봉 인라인 카드 ref 패스스루(§11-6 ④). agent 가 비우면 omitempty 로 미전송.
						for _, d := range resp.GetDeviceRefs() {
							wsResp.DeviceRefs = append(wsResp.DeviceRefs, wsDeviceRef{NodeID: d.GetNodeId(), Ep: d.GetEp()})
						}
						for _, sg := range resp.GetSuggestions() {
							wsResp.Suggestions = append(wsResp.Suggestions, wsSuggestion{ID: sg.GetId(), Text: sg.GetSuggestionText()})
						}
					case *pbAgent.ChatStreamResponse_Error:
						wsResp.Error = p.Error
					}

					respBytes, _ := json.Marshal(wsResp)
					if err := ws.WriteMessage(websocket.TextMessage, respBytes); err != nil {
						connLog.Error("WebSocket write failed", "err", err)
						return
					}
				}
			}
		}(cancel, ctx)
	}
}

// handleSync reads the current device-state snapshot from Redis and sends it to a single client.
// 정본: redis-keys §3 — state:device:attr:{node}:{ep} (Hash, 필드 cl:{cl}:{attr}·availability).
// 열거는 index Set SMEMBERS → 파이프라인 HGETALL (SCAN MATCH 금지, §1.4).
func (s *GatewayServer) handleSync(ws *SafeWebSocket) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	members, err := GlobalRedis.client.SMembers(ctx, "omnihub:state:device:attr:index").Result()
	if err != nil {
		log.Warn("Redis SMEMBERS failed during sync", "err", err)
		return
	}
	if len(members) == 0 {
		return
	}

	pipe := GlobalRedis.client.Pipeline()
	cmds := make([]*redis.MapStringStringCmd, len(members))
	for i, m := range members {
		cmds[i] = pipe.HGetAll(ctx, "omnihub:state:device:attr:"+m)
	}
	_, _ = pipe.Exec(ctx)

	for i, m := range members {
		// m = "{node_id}:{ep}"
		mp := strings.SplitN(m, ":", 2)
		if len(mp) != 2 {
			continue
		}
		nodeID := mp[0]
		var ep int32
		if _, err := fmt.Sscanf(mp[1], "%d", &ep); err != nil {
			continue
		}
		fields, err := cmds[i].Result()
		if err != nil {
			continue
		}
		for field, raw := range fields {
			// cl:{cl}:{attr}  (availability 등 비-cl 필드는 device_state 스냅샷에서 제외)
			fparts := strings.SplitN(field, ":", 3)
			if len(fparts) != 3 || fparts[0] != "cl" {
				continue
			}
			var cl int32
			if _, err := fmt.Sscanf(fparts[1], "%d", &cl); err != nil {
				continue
			}
			sendDeviceState(ws, DeviceStateMsg{
				Type:      "device_state",
				NodeID:    nodeID,
				EP:        ep,
				CL:        cl,
				Attribute: fparts[2],
				Value:     parseRedisValue(raw),
			})
		}
	}
}

func (s *GatewayServer) sendWSError(ws *SafeWebSocket, code, details string) {
	errResp := WSResponse{
		Type:  "chat",
		Error: fmt.Sprintf("[%s] %s", code, details),
	}
	bytes, _ := json.Marshal(errResp)
	_ = ws.WriteMessage(websocket.TextMessage, bytes)
}

// WSRequest represents incoming payload from client
type WSRequest struct {
	Type      string         `json:"type"`            // "auth" | "sync" | "control" | "chat"
	Token     string         `json:"token,omitempty"` // type:auth — in-band OTT (auth.md §2.1 ③⑤)
	Message   string         `json:"message"`
	SessionID string         `json:"session_id"`
	NodeID    string         `json:"node_id"`
	EP        int32          `json:"ep"`
	CL        int32          `json:"cl"`
	Command   string         `json:"command"`
	Value     map[string]any `json:"value"`
}

// WSResponse represents outbound payload to client
type WSResponse struct {
	Type  string `json:"type"`
	ReqID string `json:"req_id,omitempty"`
	Token string `json:"token,omitempty"`
	Done  bool   `json:"done,omitempty"`
	Error string `json:"error,omitempty"`
	// 인라인 액션 카드(frontend.md §11-6 ④) — done 프레임에서만 채워 전달(agent 권위).
	DeviceRefs  []wsDeviceRef  `json:"device_refs,omitempty"`
	Suggestions []wsSuggestion `json:"suggestions,omitempty"`
}

// 인라인 카드 와이어(WS chat done) — agent ChatStreamResponse 의 device_refs/suggestions 를 lean 투영.
type wsDeviceRef struct {
	NodeID string `json:"node_id"`
	Ep     uint32 `json:"ep"`
}

type wsSuggestion struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// DeviceStateMsg is the canonical wire format for device state events (real-time and sync).
type DeviceStateMsg struct {
	Type      string `json:"type"`
	Ts        string `json:"ts,omitempty"`
	NodeID    string `json:"node_id"`
	EP        int32  `json:"ep"`
	CL        int32  `json:"cl"`
	Attribute string `json:"attribute"`
	Value     any    `json:"value"`
}

// CommissioningResultMsg is the WS payload pushed to clients when a Matter
// device commissioning completes (success/failure). 'device_state'와 동일하게
// type 디스크리미네이터 기반 flat JSON.
type CommissioningResultMsg struct {
	Type    string `json:"type"` // "commissioning_result"
	Success bool   `json:"success"`
	NodeID  string `json:"node_id,omitempty"`
	Reason  string `json:"reason,omitempty"`
	// POST /api/devices/commission 의 202 body 값과 매칭 — 동시 요청 상관관계(DM2 §1-1).
	CommissionID string `json:"commission_id,omitempty"`
}

type wsFrame struct {
	mtype int
	data  []byte
}
