package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/redis/go-redis/v9"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	pbAgent "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/agent"
	pbEvents "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/events"
	pbMatter "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/matter"
	pbSupervisor "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/supervisor"
	pbTypes "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/types"
	"github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/shared-go/auth_s2s"
	"github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/shared-go/health"
	"github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/shared-go/logger"
	"github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/shared-go/transport"
	"google.golang.org/protobuf/proto"
)

var log = logger.New("gateway")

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

// closeWS sends a Close control frame (so the client re-auths instead of blind-reconnecting,
// the post-hijack analog of §277 "403 후 종료") then closes the socket.
func closeWS(ws *SafeWebSocket, code int, reason string) {
	_ = ws.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(code, reason))
	_ = ws.Close()
}

// Native gRPC ServiceConfig for UDS robust resilience retries (D8)
const grpcRetryConfig = `{
	"methodConfig": [{
		"name": [{}],
		"waitForReady": true,
		"retryPolicy": {
			"maxAttempts": 5,
			"initialBackoff": "0.1s",
			"maxBackoff": "1.5s",
			"backoffMultiplier": 2.0,
			"retryableStatusCodes": ["UNAVAILABLE", "ABORTED"]
		}
	}]
}`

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

// wsHub tracks all active WebSocket connections — broadcast set + per-user index
// (per-user는 N6 ws_active refcount + 알림 토스트 타깃 push에 사용).
var (
	wsClients   = make(map[*SafeWebSocket]struct{})
	wsUserConns = make(map[string]map[*SafeWebSocket]struct{}) // user_id → conns
	wsClientsMu sync.Mutex
)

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

// FloorplanChangedMsg is the WS signal pushed to dashboards (월패드·웹) when floorplan geometry
// or a device pin changes (§13-6 live-bound). signal-only, scope-aware refetch (geometry·placement 분리):
// scope=geometry → GET /api/floorplan · scope=placement → GET /api/placements (geometry 재-fetch 회피).
type FloorplanChangedMsg struct {
	Type    string `json:"type"`              // 항상 "floorplan_changed"
	Scope   string `json:"scope"`             // "geometry" | "placement"
	Version int    `json:"version,omitempty"` // geometry: 새 floorplan version
	NodeID  string `json:"node_id,omitempty"` // placement: 대상 node
	Action  string `json:"action,omitempty"`  // "save"|"delete"(geometry) · "set"|"remove"(placement)
}

// publishFloorplanChanged emits the §13-6 live-bound signal (Stage 1). best-effort — DB write 는
// 이미 커밋됐으므로 발행 실패가 요청을 깨지 않는다(다음 GET 으로 수렴). Redis 브리지(Stage 2)가 팬아웃.
func publishFloorplanChanged(ctx context.Context, msg FloorplanChangedMsg) {
	payload, err := json.Marshal(msg)
	if err != nil {
		log.Warn("failed to marshal floorplan_changed signal", "err", err)
		return
	}
	pubCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := GlobalRedis.PublishFloorplanChanged(pubCtx, payload); err != nil {
		log.Warn("floorplan_changed publish failed (best-effort)", "scope", msg.Scope, "err", err)
	}
}

// publishDeviceRegistryChanged emits the device-registry live-bound signal (best-effort).
// space_id/label assign 직후 호출 — 수신 대시보드가 /api/devices refetch.
func publishDeviceRegistryChanged(ctx context.Context) {
	if GlobalRedis == nil {
		return
	}
	pubCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := GlobalRedis.PublishDeviceRegistryChanged(pubCtx, []byte(`{"type":"device_registry_changed"}`)); err != nil {
		log.Warn("device_registry_changed publish failed (best-effort)", "err", err)
	}
}

// CommissioningResultMsg is the WS payload pushed to clients when a Matter
// device commissioning completes (success/failure). 'device_state'와 동일하게
// type 디스크리미네이터 기반 flat JSON.
type CommissioningResultMsg struct {
	Type    string `json:"type"` // "commissioning_result"
	Success bool   `json:"success"`
	NodeID  string `json:"node_id,omitempty"`
	Reason  string `json:"reason,omitempty"`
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

func marshalDeviceState(msg DeviceStateMsg) []byte {
	b, _ := json.Marshal(msg)
	return b
}

func broadcastDeviceState(msg DeviceStateMsg) {
	broadcastToAll(marshalDeviceState(msg))
}

func sendDeviceState(ws *SafeWebSocket, msg DeviceStateMsg) {
	_ = ws.WriteMessage(websocket.TextMessage, marshalDeviceState(msg))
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

// responseCache is a simple in-memory cache with ETag and 60-second TTL.
type responseCache struct {
	mu        sync.RWMutex
	data      []byte
	etag      string
	expiresAt time.Time
}

func (c *responseCache) get() (data []byte, etag string, valid bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if time.Now().Before(c.expiresAt) {
		return c.data, c.etag, true
	}
	return nil, "", false
}

func (c *responseCache) set(data []byte, etag string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.data = data
	c.etag = etag
	c.expiresAt = time.Now().Add(60 * time.Second)
}

func (c *responseCache) invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.expiresAt = time.Time{}
}

func computeETag(data []byte) string {
	sum := sha256.Sum256(data)
	return fmt.Sprintf(`"%x"`, sum[:8])
}

type GatewayServer struct {
	db               *sql.DB
	agentClient      pbAgent.AgentServiceClient
	matterClient     pbMatter.MatterServiceClient
	supervisorClient pbSupervisor.SupervisorServiceClient
	spacesCache      responseCache
	devicesCache     responseCache
	s2sClient        *AuthS2SClient
	presenceMu       sync.Map // userID → *sync.Mutex (writePresence read-modify-publish 직렬화, 세대 규모라 무한증가 무관)
}

func main() {
	// 1. Initialize configuration with intelligent fallbacks (config.go)
	LoadConfig()

	// 2. Initialize SQLite Database and apply migrations (db.go)
	db, err := InitDatabase()
	if err != nil {
		log.Error("CRITICAL: Failed to initialize database", "err", err, "event", "service.startup_failed")
		os.Exit(1)
	}
	defer db.Close()

	// 3. Initialize Control Network Redis UDS Connection (redis.go)
	rdb, err := InitRedis()
	if err != nil {
		log.Error("CRITICAL: Failed to initialize Redis", "err", err, "event", "service.startup_failed")
		os.Exit(1)
	}
	defer rdb.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// 4. Dial Agent Service with robust connection retry policy (D8 / grpcRetryConfig)
	agentTarget := transport.Resolve(GlobalConfig.AgentGRPC).DialTarget()
	log.Info("Connecting to Agent Service", "target", agentTarget)
	agentConn, err := grpc.NewClient(
		agentTarget,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultServiceConfig(grpcRetryConfig),
	)
	if err != nil {
		log.Error("CRITICAL: Failed to dial Agent Service", "err", err)
		os.Exit(1)
	}
	defer agentConn.Close()
	agentClient := pbAgent.NewAgentServiceClient(agentConn)

	// 5. Dial Matter Service with robust connection retry policy (D8 / grpcRetryConfig)
	matterTarget := transport.Resolve(GlobalConfig.MatterGRPC).DialTarget()
	log.Info("Connecting to Matter Service", "target", matterTarget)
	matterConn, err := grpc.NewClient(
		matterTarget,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultServiceConfig(grpcRetryConfig),
	)
	if err != nil {
		// Log warning but continue, as Matter might be commissioned later or start asynchronously
		log.Warn("Could not establish immediate dial to Matter Service UDS", "err", err)
	}
	defer matterConn.Close()
	matterClient := pbMatter.NewMatterServiceClient(matterConn)

	// 5b. Dial Supervisor (확장 제어 평면 — 네트워크 격리 단독, option 2: insecure·토큰 없음).
	supervisorTarget := transport.Resolve(GlobalConfig.SupervisorGRPC).DialTarget()
	log.Info("Connecting to Supervisor Service", "target", supervisorTarget)
	supervisorConn, err := grpc.NewClient(
		supervisorTarget,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultServiceConfig(grpcRetryConfig),
	)
	if err != nil {
		// 확장 관리 외 코어 흐름은 Supervisor 무관 → 경고만(확장 미설치 환경 허용).
		log.Warn("Could not dial Supervisor Service (extension routes degraded)", "err", err)
	}
	defer supervisorConn.Close()
	supervisorClient := pbSupervisor.NewSupervisorServiceClient(supervisorConn)

	// 6. Start UDS gRPC Server (grpc_server.go)
	grpcServer, err := StartGRPCServer(ctx, db)
	if err != nil {
		log.Error("CRITICAL: Failed to start gRPC Server", "err", err, "event", "service.startup_failed")
		os.Exit(1)
	}
	_ = grpcServer // kept in life span via context management inside StartGRPCServer

	authServerURL := os.Getenv("AUTH_SERVER_URL")
	if authServerURL == "" {
		log.Error("CRITICAL: AUTH_SERVER_URL environment variable is required")
		os.Exit(1)
	}
	// S2S 자격(gateway-s2s 클라이언트)은 필수다. 과거의 silent 기본값
	// (test-client-cc)은 env 누락을 조용히 통과시켜, seed의 gateway-s2s와 불일치한 채
	// 토큰 발급/PIN 위임이 런타임 403으로 깨졌다
	// (gateway-code-review-2026-06-03 §S2S). AUTH_SERVER_URL 가드와 동형으로 fail-fast.
	s2sClientID := os.Getenv("S2S_CLIENT_ID")
	s2sClientSecret := os.Getenv("S2S_CLIENT_SECRET")
	if s2sClientID == "" || s2sClientSecret == "" {
		log.Error("CRITICAL: S2S_CLIENT_ID and S2S_CLIENT_SECRET are required (gateway-s2s client)")
		os.Exit(1)
	}
	s2sClient := NewAuthS2SClient(authServerURL, s2sClientID, s2sClientSecret)

	log.Info("Bootstrapping user profiles from auth-server")
	if err := s2sClient.BootstrapProfiles(ctx); err != nil {
		log.Warn("Failed to bootstrap user profiles from auth-server", "err", err)
	}

	server := &GatewayServer{
		db:               db,
		agentClient:      agentClient,
		matterClient:     matterClient,
		supervisorClient: supervisorClient,
		s2sClient:        s2sClient,
	}

	// 7. Register REST / WS API Handlers
	cors := withCORS

	loggingMiddleware := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			reqID := r.Header.Get("X-Request-Id")
			if reqID == "" {
				reqID = uuid.NewString() // Tyk 없는 개발환경 폴백
			}
			corrID := r.Header.Get("X-Correlation-Id")
			if corrID == "" {
				corrID = reqID // 설계 원칙: 없으면 reqID로 채움
			}
			userID := r.Header.Get("X-User-Id")
			if userID == "" {
				userID = "anonymous"
			}

			// X5 — ambient trace 컨텍스트(traceKey) 확립: 이후 InfoContext(ctx,…)가 자동으로
			// trace.{request_id,correlation_id} 방출(L1 "context 키 미채움" 해소). 문자열 키는
			// 다운스트림 gRPC metadata 전파용으로 병존 유지.
			ctx := logger.ContextWithTrace(r.Context(), reqID, corrID)
			ctx = context.WithValue(ctx, "x-request-id", reqID)
			ctx = context.WithValue(ctx, "x-correlation-id", corrID)

			rw := &responseWriter{ResponseWriter: w, statusCode: http.StatusOK}
			h(rw, r.WithContext(ctx))
			duration := time.Since(start)
			log.DebugContext(ctx, "REST API Request Processed",
				"method", r.Method,
				"path", r.URL.Path,
				"status", rw.statusCode,
				"duration_ms", duration.Milliseconds(),
				"user_id", userID,
				"ip", r.RemoteAddr,
			)
		}
	}

	http.HandleFunc("/ws", loggingMiddleware(server.handleWebSocket))
	http.HandleFunc("/api/spaces", loggingMiddleware(cors(server.handleSpaces)))
	http.HandleFunc("/api/spaces/", loggingMiddleware(cors(server.handleSpaces))) // PUT/DELETE /api/spaces/{id}
	http.HandleFunc("/api/devices", loggingMiddleware(cors(server.handleDevices)))
	http.HandleFunc("/api/devices/", loggingMiddleware(cors(server.handleDevices)))
	http.HandleFunc("/api/devices/commission", loggingMiddleware(cors(server.handleCommission)))
	http.HandleFunc("/api/devices/control", loggingMiddleware(cors(server.handleControl)))
	http.HandleFunc("/api/floorplan", loggingMiddleware(cors(server.handleFloorplan)))   // GET/PUT/DELETE geometry JSON (§13-6)
	http.HandleFunc("/api/placements", loggingMiddleware(cors(server.handlePlacements))) // GET 전체 핀 좌표(resident, geometry와 분리된 read §13-6)
	// 주의: /api/devices/{node}/placement 는 별도 라우트가 아니라 handleDevices 내부에서 dparts[4]=="placement" 로 분기(라우팅 충돌 회피).
	http.HandleFunc("/api/automation/rules", loggingMiddleware(cors(server.handleAutomationRules)))
	http.HandleFunc("/api/automation/rules/", loggingMiddleware(cors(server.handleAutomationRules)))
	http.HandleFunc("/api/automation/suggestions", loggingMiddleware(cors(server.handleAutomationSuggestions)))
	http.HandleFunc("/api/automation/suggestions/", loggingMiddleware(cors(server.handleAutomationSuggestions)))
	http.HandleFunc("/api/chat/sessions", loggingMiddleware(cors(server.handleChatSessions)))  // GET 본인 세션 목록(Agent ListChatSessions 프록시, D29)
	http.HandleFunc("/api/chat/history", loggingMiddleware(cors(server.handleChatHistory)))    // GET ?session_id= 본인 세션 이력(Agent GetChatHistory 프록시, D29)
	http.HandleFunc("/api/household", loggingMiddleware(cors(server.handleHousehold)))
	http.HandleFunc("/api/wallpad/members", loggingMiddleware(cors(server.handleWallpadMembers)))                // GET 로스터(월패드 이름 선택, resident)
	http.HandleFunc("/api/wallpad/chat-auth", loggingMiddleware(cors(server.handleWallpadChatAuth)))             // POST PIN 위임→OTT (월패드 chat 승급, §2.9)
	http.HandleFunc("/api/wallpad/bootstrap-token", loggingMiddleware(cors(server.handleWallpadBootstrapToken))) // GET 키리스 브로커(네트워크 게이트, secret 서버측, auth.md §2.1)
	http.HandleFunc("/api/setup/status", loggingMiddleware(cors(server.handleSetupStatus)))                      // GET first-run 감지(keyless 집계, D19 §4)
	http.HandleFunc("/api/member-profiles", loggingMiddleware(cors(server.handleMemberProfiles)))                // GET 목록(admin:*)
	http.HandleFunc("/api/member-profiles/", loggingMiddleware(cors(server.handleMemberProfiles)))               // GET·PUT /{user_id|me} (admin:*/self)
	http.HandleFunc("/api/presence/device/register", loggingMiddleware(cors(server.handlePresenceDeviceRegister)))
	http.HandleFunc("/api/presence/heartbeat", loggingMiddleware(cors(server.handlePresenceHeartbeat)))
	http.HandleFunc("/api/health/services", loggingMiddleware(cors(server.handleHealthServices)))
	http.HandleFunc("/api/admin/system/containers", loggingMiddleware(cors(server.handleAdminSystemContainers))) // GET 재시작 텔레메트리(admin:*, crash-loop 가시성 D12 §3)
	http.HandleFunc("/api/extensions", loggingMiddleware(cors(server.handleExtensions)))                         // GET 목록(sys:extensions 1-hop)
	http.HandleFunc("/api/extensions/", loggingMiddleware(cors(server.handleExtensionItem)))                     // GET/PUT config/POST enable·disable/DELETE → Supervisor gRPC
	http.HandleFunc("/health", loggingMiddleware(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("OK"))
	}))

	// 8. Subscribe to device attribute_changed events and broadcast to all WS clients
	go func() {
		sub := GlobalRedis.client.Subscribe(ctx, "omnihub:event:device:attribute_changed")
		defer sub.Close()
		ch := sub.Channel()
		for {
			select {
			case <-ctx.Done():
				return
			case msg, ok := <-ch:
				if !ok {
					return
				}
				var evt pbEvents.AttributeChangedEvent
				if err := proto.Unmarshal([]byte(msg.Payload), &evt); err != nil {
					log.Warn("Failed to decode AttributeChangedEvent, skipping broadcast", "err", err)
					continue
				}
				var value any
				switch v := evt.Value.(type) {
				case *pbEvents.AttributeChangedEvent_BoolVal:
					if v.BoolVal {
						value = int32(1)
					} else {
						value = int32(0)
					}
				case *pbEvents.AttributeChangedEvent_Int32Val:
					value = v.Int32Val
				case *pbEvents.AttributeChangedEvent_DoubleVal:
					value = v.DoubleVal
				case *pbEvents.AttributeChangedEvent_StringVal:
					value = v.StringVal
				}
				broadcastDeviceState(DeviceStateMsg{
					Type:      "device_state",
					Ts:        evt.Ts,
					NodeID:    evt.NodeId,
					EP:        evt.Ep,
					CL:        evt.Cl,
					Attribute: evt.Attribute,
					Value:     value,
				})
			}
		}
	}()

	// 8.1 Subscribe to Matter commissioning_result and push outcome to WS clients.
	// 신규 기기 페어링 성공/실패를 사용자에게 전달(특히 실패는 이 경로가 유일).
	go func() {
		sub := GlobalRedis.client.Subscribe(ctx, "omnihub:event:device:commissioning_result")
		defer sub.Close()
		ch := sub.Channel()
		for {
			select {
			case <-ctx.Done():
				return
			case msg, ok := <-ch:
				if !ok {
					return
				}
				var evt pbEvents.CommissioningResultEvent
				if err := proto.Unmarshal([]byte(msg.Payload), &evt); err != nil {
					log.Warn("Failed to decode CommissioningResultEvent, skipping broadcast", "err", err)
					continue
				}
				log.Info("Commissioning result received", "success", evt.Success, "node_id", evt.NodeId, "reason", evt.Reason, "event", commissionEvent(evt.Success))
				// 커미셔닝 성공 시 미할당 기기 목록이 바뀌므로 devicesCache 무효화 — 60s TTL 동안
				// GET /api/devices 가 stale(신규 노드 미반영)을 서빙하는 것을 막는다(node_removed 8.2와 대칭).
				if evt.Success {
					server.devicesCache.invalidate()
				}
				b, _ := json.Marshal(CommissioningResultMsg{
					Type:    "commissioning_result",
					Success: evt.Success,
					NodeID:  evt.NodeId,
					Reason:  evt.Reason,
				})
				broadcastToAll(b)
			}
		}
	}()

	// 8.2 Subscribe to Matter node_removed and clean up Gateway-owned state:device:reg.
	// state:device:reg 는 Gateway 소유 키이므로 노드 삭제 정리도 Gateway 책임(svc-gateway §252,
	// redis-keys §11.3 — Matter 는 자기 소유 키만 정리하고 node_removed 발행).
	go func() {
		sub := GlobalRedis.client.Subscribe(ctx, "omnihub:event:device:node_removed")
		defer sub.Close()
		ch := sub.Channel()
		for {
			select {
			case <-ctx.Done():
				return
			case msg, ok := <-ch:
				if !ok {
					return
				}
				var evt pbEvents.NodeRemovedEvent
				if err := proto.Unmarshal([]byte(msg.Payload), &evt); err != nil {
					log.Warn("Failed to decode NodeRemovedEvent, skipping reg cleanup", "err", err)
					continue
				}
				cctx, ccancel := context.WithTimeout(ctx, 2*time.Second)
				// reg 의 {node_id}:* 전 필드(해당 노드의 모든 ep 할당) HDEL
				fields, herr := GlobalRedis.client.HKeys(cctx, RedisKeyDeviceRegs).Result()
				if herr != nil {
					log.Warn("HKEYS state:device:reg failed during node_removed cleanup", "node_id", evt.NodeId, "err", herr)
					ccancel()
					continue
				}
				prefix := evt.NodeId + ":"
				var toDel []string
				for _, f := range fields {
					if strings.HasPrefix(f, prefix) {
						toDel = append(toDel, f)
					}
				}
				if len(toDel) > 0 {
					if err := GlobalRedis.client.HDel(cctx, RedisKeyDeviceRegs, toDel...).Err(); err != nil {
						log.Warn("HDEL state:device:reg failed during node_removed cleanup", "node_id", evt.NodeId, "err", err)
					} else {
						log.Info("Cleaned up reg fields for removed node", "node_id", evt.NodeId, "ep_count", len(toDel), "event", "device.removed")
					}
				}
				ccancel()
				server.devicesCache.invalidate()
			}
		}
	}()

	// 8.2.5 평면도 live-bound(§13-6 Stage 2): floorplan_changed 신호를 구독해 전 대시보드 WS 클라에
	// 그대로 팬아웃한다. 페이로드는 이미 WS-ready JSON(FloorplanChangedMsg)이라 verbatim 전달.
	go func() {
		sub := GlobalRedis.client.Subscribe(ctx, RedisChannelFloorplanChanged)
		defer sub.Close()
		ch := sub.Channel()
		for {
			select {
			case <-ctx.Done():
				return
			case msg, ok := <-ch:
				if !ok {
					return
				}
				broadcastToAll([]byte(msg.Payload))
			}
		}
	}()

	// 기기 레지스트리 live-bound: device_registry_changed 신호를 구독해 전 대시보드 WS 클라에 verbatim 팬아웃.
	go func() {
		sub := GlobalRedis.client.Subscribe(ctx, RedisChannelDeviceRegistryChanged)
		defer sub.Close()
		ch := sub.Channel()
		for {
			select {
			case <-ctx.Done():
				return
			case msg, ok := <-ch:
				if !ok {
					return
				}
				broadcastToAll([]byte(msg.Payload))
			}
		}
	}()

	// 8.2.6 자동화 규칙 live-sync(§11-2): agent 가 발행하는 rules_updated 신호를 구독해 전 대시보드
	// WS 클라에 고정 신호 {type:automation_rules_changed} 를 팬아웃한다. 평문 페이로드("rules_updated")는
	// 무시(signal-only) — 수신 클라가 GET /api/automation/rules 로 refetch. 여러 화면 실시간 동기화.
	go func() {
		sub := GlobalRedis.client.Subscribe(ctx, RedisChannelAutomationRulesUpdated)
		defer sub.Close()
		ch := sub.Channel()
		signal := []byte(`{"type":"automation_rules_changed"}`)
		for {
			select {
			case <-ctx.Done():
				return
			case _, ok := <-ch:
				if !ok {
					return
				}
				broadcastToAll(signal)
			}
		}
	}()

	// 8.3 Presence backstop sweep (G2) — stale present=true → 외출 전환(exit 이벤트 유실 대비)
	server.startPresenceBackstop(ctx)

	// 8.4 N6: ws_active TTL refresh + 웹 알림 토스트 소비(normal pub/sub · critical Stream tail)
	startWSActiveRefresh(ctx)
	startNotifyToastConsumers(ctx)

	// 8.5 X2: Redis reconnect 재미러(콜드스타트 + 재시작) — gateway.db 소유키 재HSET→PUBLISH
	server.startReMirror()

	// 8.6 확장 라이프사이클 상태 변경 → 대시보드 WS 푸시(sys:extensions 1-hop 직독, extension-lifecycle §8.4)
	startExtensionsChangedConsumer(ctx)

	// 9. Self-heartbeat (sys:health:gateway) — 멀티 리더 liveness 모델
	hbStop := health.StartHeartbeat(ctx, GlobalRedis.client, "gateway", log)

	// Graceful OS signal handling
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)

	httpServer := &http.Server{
		Addr:    ":" + GlobalConfig.Port,
		Handler: nil,
	}

	go func() {
		log.Info("Gateway HTTP/WS server listening", "port", GlobalConfig.Port)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Error("Failed to start Gateway HTTP server", "err", err)
			os.Exit(1)
		}
	}()

	sig := <-sigChan
	log.Info("Termination signal received, shutting down gracefully", "signal", sig)
	hbStop() // DEL sys:health:gateway (즉시 사망 신호)
	cancel() // Cancels UDS gRPC Server and stops goroutines

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		log.Error("HTTP Server graceful shutdown failed", "err", err)
	}

	log.Info("Gateway Service terminated safely")
}

// -----------------------------------------------------------------------------
// Authentication and Authorization Helpers
// -----------------------------------------------------------------------------

type UserSession struct {
	ID        string
	Name      string
	Email     string
	Groups    []string // aib-auth JWT "groups" claim (파싱만 — 인가 미사용)
	Scopes    []string // aib-auth JWT "scopes" claim — 인가 단일근거 (auth.md §2.5)
	IsWallpad bool     // 월패드 기기 신원-매핑 세션 (user=null, scopes 합성). auth.md §2.1, D26 #2
}

// parseTykHeaderList decodes a Tyk-injected JWT *array* claim header (X-User-Groups,
// carrying `groups`). aib-auth keeps groups/roles as arrays (RFC 9068 §7.2.1 / SCIM), and
// Tyk renders an array claim via `$tyk_context.jwt_claims_<name>` as a COMMA-joined,
// URL-ENCODED string — NOT a JSON array. Captured live from tykio/tyk-gateway:v5.8.14:
//
//	groups ["omnihub-residents"] -> "omnihub-residents"
//	groups ["a:b","c:d"]         -> "a%3Ab,c%3Ad"
//
// Split on comma first, then URL-decode each token (decode-first would mis-split on
// an encoded %2C). The current group vocabulary contains no embedded commas.
// This is the array-claim wire contract (auth.md §2.5).
//
// NOTE: scopes do NOT use this path. As of aib-auth v0.15.0 the `scope` claim is a
// single space-separated string (RFC 8693 §4.2), parsed by parseScopeHeader.
func parseTykHeaderList(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		decoded, err := url.QueryUnescape(p)
		if err != nil {
			continue // malformed % sequence — fail-closed, drop the token
		}
		decoded = strings.TrimSpace(decoded)
		if decoded != "" {
			out = append(out, decoded)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// parseScopeHeader decodes the Tyk-injected X-User-Scopes header, carrying the JWT
// `scope` claim. As of aib-auth v0.15.0 this is a singular, SPACE-separated, VERBATIM
// string (RFC 9068 §2.2.3.2 / RFC 8693 §4.2 / RFC 6749 §3.3) — not an array. Tyk passes
// a string claim through with NO URL-encoding, so this splits on whitespace and does NOT
// URL-decode (decoding would corrupt a literal % a scope might contain). System
// scope-tokens carry no embedded spaces, so strings.Fields is exact. (auth.md §2.5)
//
//	scope "admin:* omnihub:resident" -> "admin:* omnihub:resident" -> ["admin:*","omnihub:resident"]
func parseScopeHeader(s string) []string {
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return nil
	}
	return fields
}

// authenticate extracts and verifies authorization tokens/headers injected by Tyk Gateway (auth.md)
func (s *GatewayServer) authenticate(r *http.Request) (*UserSession, error) {
	// 월패드 baseline 신원-매핑 (auth.md §2.1, D26 #2):
	// service 토큰만 role(단수) 클레임을 가지며 그 값은 SERVICE다(사용자 토큰은 roles 복수 →
	// X-User-Role 빈 값, token.go:248 vs :509). 따라서 X-User-Role=="SERVICE"는 service 토큰
	// 판별자이고, 그 중 client_id가 월패드일 때만 omnihub:resident 기기 세션으로 매핑한다(user=null).
	// service 토큰엔 scope 클레임이 없으므로 scope는 코드가 합성(coarse). critical·admin은 미포함
	// → 공용 월패드 구조적 제외 불변식(§9) 자동 충족.
	if r.Header.Get("X-User-Role") == "SERVICE" {
		clientID := r.Header.Get("X-Client-Id")
		if clientID == GlobalConfig.WallpadS2SClientID {
			return &UserSession{
				Scopes:    []string{"omnihub:resident"},
				IsWallpad: true,
			}, nil
		}
		// SERVICE이지만 월패드가 아닌 토큰(타 service 클라이언트)은 공개 경로 신원이 없다 → 거부(fail-closed).
		return nil, fmt.Errorf("unauthorized: non-wallpad SERVICE token on public path (client_id=%q)", clientID)
	}

	userID := r.Header.Get("X-User-Id")
	userEmail := r.Header.Get("X-User-Email")
	userName := r.Header.Get("X-User-Name") // Optional name if resolved by Tyk

	// Tyk-injected identity headers (mandatory path — all requests must pass through Tyk).
	// 인가는 X-User-Scopes 단일근거이므로 role 헤더는 신원 판정에 쓰지 않는다(사용자 경로).
	if userID != "" {
		return &UserSession{
			ID:     userID,
			Name:   userName,
			Email:  userEmail,
			Groups: parseTykHeaderList(r.Header.Get("X-User-Groups")),
			Scopes: parseScopeHeader(r.Header.Get("X-User-Scopes")),
		}, nil
	}

	return nil, fmt.Errorf("unauthorized: missing Tyk-injected identity headers")
}

// authorize gates a request on a single required scope (auth.md §2.5 — X-User-Scopes 단일근거).
// 모델 A 2계층 (D23-2 G1): 일반 작업=omnihub:resident / 물리·파괴적 소수=omnihub:critical.
// omnihub-residents 그룹은 게이팅에 쓰지 않는다(파싱만). requiredScope 보유 여부만 판단한다.
func (s *GatewayServer) authorize(w http.ResponseWriter, r *http.Request, requiredScope string) (*UserSession, bool) {
	session, err := s.authenticate(r)
	if err != nil {
		log.Error("Authentication failed", "err", err)
		http.Error(w, "401 Unauthorized: Identity validation failed", http.StatusUnauthorized)
		return nil, false
	}

	if !containsString(session.Scopes, requiredScope) {
		log.Warn("Authorization denied: insufficient scope", "user", session.ID, "required", requiredScope)
		// RFC 9470/6750 step-up 챌린지 — critical 만 elevatable(PASSWORD/MFA/PASSKEY). 클라(aib-auth SDK
		// fetchWithStepUp)가 이 헤더를 읽어 onStepUp→elevate→재시도를 자동 수행한다. resident 등 baseline
		// 결여는 승격 대상이 아니므로(거주자 자체가 아님) 챌린지를 보내지 않는다.
		if requiredScope == "omnihub:critical" {
			w.Header().Set("WWW-Authenticate", `Bearer error="insufficient_scope", scope="omnihub:critical"`)
		}
		http.Error(w, "403 Forbidden: insufficient scope", http.StatusForbidden)
		return nil, false
	}

	return session, true
}

func containsString(slice []string, s string) bool {
	return slices.Contains(slice, s)
}

// looksLikeJWT discriminates an in-band WS auth token: a compact JWS (월패드 client 토큰, ④[B])
// has exactly two dots, whereas an OTT (token_type:"UUID", ④[A]) has none. auth.md §2.1.
func looksLikeJWT(token string) bool {
	return strings.Count(token, ".") == 2
}

// wsSession is the resolved identity of an in-band WS auth token.
type wsSession struct {
	id        string
	name      string
	scopes    []string
	isWallpad bool // 월패드 baseline 기기 세션(user=null, scope 합성). chat 불가(PIN 위임 필요).
}

// resolveWSToken resolves an in-band WS auth token to a session (auth.md §2.1 ④). keyless WS는
// Tyk 우회 경로(헤더 주입 없음)라 두 종류를 Gateway가 직접 판별·검증한다:
//   - [A] OTT(UUID, 0 dots) → S2S VerifyOneTimeToken → 실사용자 세션.
//   - [B] client JWT(2 dots) → 로컬 VerifyServiceToken(§5 fail-closed) + client_id==월패드 확인
//     → omnihub:resident 기기 세션(user=null). service 토큰엔 scope 클레임이 없어 scope는 합성 상수.
func (s *GatewayServer) resolveWSToken(ctx context.Context, token string) (*wsSession, error) {
	if looksLikeJWT(token) {
		claims, err := s.s2sClient.VerifyServiceToken(ctx, token)
		if err != nil {
			return nil, fmt.Errorf("service token verification failed: %w", err)
		}
		if claims.ClientID != GlobalConfig.WallpadS2SClientID {
			return nil, fmt.Errorf("non-wallpad service token on WS (client_id=%q)", claims.ClientID)
		}
		return &wsSession{id: claims.ClientID, scopes: []string{"omnihub:resident"}, isWallpad: true}, nil
	}
	id, name, scopes, err := s.s2sClient.VerifyOneTimeToken(ctx, token)
	if err != nil {
		return nil, err
	}
	return &wsSession{id: id, name: name, scopes: scopes}, nil
}

// jsonResponse helper to respond with JSON structured payloods
func jsonResponse(w http.ResponseWriter, statusCode int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(statusCode)
	_ = json.NewEncoder(w).Encode(data)
}

// -----------------------------------------------------------------------------
// REST API Handlers
// -----------------------------------------------------------------------------

// handleWallpadMembers serves the household member roster for the wallpad name picker
// (GET /api/wallpad/members, D26 #5 · auth.md §2.9). resident-gated: 주 소비자는 월패드
// baseline 세션(omnihub:resident 신원-매핑)이며, 사용자가 PIN-chat 승급 전 이름을 고르는
// 용도다. {id,name}만 투영(PII 차단). 단일 세대라 무필터 = 전체 거주자(take≤50).
func (s *GatewayServer) handleWallpadMembers(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "405 Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
		return
	}
	members, err := s.s2sClient.ListMembers(r.Context())
	if err != nil {
		log.Error("Failed to list household members", "err", err)
		http.Error(w, "500 Internal Server Error: member roster unavailable", http.StatusInternalServerError)
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{"members": members})
}

// handleWallpadChatAuth performs the wallpad PIN delegation → WS OTT exchange (auth.md §2.9
// Option A, D26 #4). POST /api/wallpad/chat-auth {user_id, pin}. 월패드 기기 전용(SERVICE 신원).
// Gateway가 gateway-s2s 자격으로 ③ PIN 검증·사용자 토큰 발급 → ④ 그 토큰으로 OTT 발급을 중개하고,
// 월패드엔 OTT만 반환한다(사용자 토큰 미반환·미캐시). 월패드는 그 OTT로 WS를 ⑤ 재인증해 chat 승급.
func (s *GatewayServer) handleWallpadChatAuth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "405 Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	session, err := s.authenticate(r)
	if err != nil {
		http.Error(w, "401 Unauthorized", http.StatusUnauthorized)
		return
	}
	if !session.IsWallpad { // chat-auth는 월패드 기기 전용 (PIN 위임 중개) — 일반 사용자 거부
		log.Warn("chat-auth denied: not a wallpad device session", "user", session.ID)
		http.Error(w, "403 Forbidden: wallpad device only", http.StatusForbidden)
		return
	}

	var body struct {
		UserID string `json:"user_id"`
		PIN    string `json:"pin"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.UserID == "" || body.PIN == "" {
		http.Error(w, "400 Bad Request: user_id and pin are required", http.StatusBadRequest)
		return
	}

	// ③④ PIN 위임 → OTT (PIN 토큰은 래퍼 내부에서 폐기, OTT만 escape).
	ott, err := s.s2sClient.IssueChatAuthOTT(r.Context(), body.UserID, body.PIN)
	if err != nil {
		// PIN 도메인 에러(invalid_pin·pin_locked·pin_not_set 등)는 코드·상태 그대로 전파(재시도 금지 — lockout 보호).
		if se, ok := auth_s2s.AsS2sError(err); ok {
			log.Warn("wallpad chat-auth PIN delegation rejected", "user", body.UserID, "code", se.Code, "status", se.StatusCode)
			jsonResponse(w, se.StatusCode, map[string]any{"error": se.Code, "message": se.Message})
			return
		}
		log.Error("wallpad chat-auth exchange failed", "user", body.UserID, "err", err)
		http.Error(w, "502 Bad Gateway: chat-auth exchange failed", http.StatusBadGateway)
		return
	}

	jsonResponse(w, http.StatusOK, map[string]any{"token": ott, "scope": wsOTTScope})
}

// handleSetupStatus aggregates the first-run readiness signals into a resumable status
// (D19 §4 · svc-gateway.md §56, D26 #7). KEYLESS (토큰 전 단계 — 마법사 진입 감지):
//
//	GET /api/setup/status → {configured, missing:[admin|address|spaces]}
//	configured = bootstrapped(aib-auth) ∧ address(household) ∧ spaces>0
//
// 웰패드/마법사는 1콜로 재개 지점을 안다. 로직은 Gateway에 두고 프론트는 얇게 유지한다.
func (s *GatewayServer) handleSetupStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "405 Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	ctx := r.Context()

	bootstrapped, err := s.s2sClient.IsBootstrapped(ctx)
	if err != nil {
		log.Error("setup/status: aib-auth bootstrap check failed", "err", err)
		http.Error(w, "503 Service Unavailable: cannot determine bootstrap status", http.StatusServiceUnavailable)
		return
	}

	hh, err := GetHouseholdSnapshot(ctx, s)
	if err != nil {
		log.Error("setup/status: household read failed", "err", err)
		http.Error(w, "500 Internal Server Error", http.StatusInternalServerError)
		return
	}
	hasAddress := hh["address"] != ""

	var spaceCount int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM spaces").Scan(&spaceCount); err != nil {
		log.Error("setup/status: spaces count failed", "err", err)
		http.Error(w, "500 Internal Server Error", http.StatusInternalServerError)
		return
	}

	// missing[]는 비어도 []로 직렬화되도록 non-nil 초기화.
	missing := []string{}
	if !bootstrapped {
		missing = append(missing, "admin")
	}
	if !hasAddress {
		missing = append(missing, "address")
	}
	if spaceCount == 0 {
		missing = append(missing, "spaces")
	}
	// 비게이팅 코어 health 요약(동봉) — first-run 클라이언트(keyless·토큰 전)가 1콜로
	// "설정됐나(configured) + 서비스 떴나(core)"를 안다. configured는 health에 영향받지 않는다
	// (온보딩 완료는 런타임 가동과 별개; 온보딩 자체는 코어서비스 불요). best-effort·bounded.
	// ⚠️ keyless 경로이므로 **coarse `overall` 롤업만** 노출한다(per-service/확장 이름 열거 금지 —
	// 무인증 정보노출 방지, 보안리뷰 2026-06-21). 상세 `{services}`는 resident-gated
	// `/api/health/services`에 유지(sibling-path gate parity).
	hctx, hcancel := context.WithTimeout(ctx, 2*time.Second)
	overall, _ := s.coreHealthSummary(hctx)["overall"].(string)
	hcancel()

	jsonResponse(w, http.StatusOK, map[string]any{
		"configured": len(missing) == 0,
		"missing":    missing,
		"core":       map[string]any{"overall": overall},
	})
}

// withCORS wraps a handler with the gateway's permissive CORS headers and short-circuits the
// OPTIONS preflight. Access-Control-Allow-Methods MUST list every non-simple method the SPA uses
// (PUT·DELETE trigger a preflight; absence blocks them in the browser even though direct-handler
// unit tests pass). GET/POST are simple but listed for completeness.
// Allow-Headers MUST list every non-simple request header the SPA/wallpad send cross-origin:
// Authorization(JWT Bearer 전 라우트)·X-Presence-Token(presence heartbeat)은 preflight 에서
// 화이트리스트되지 않으면 dev cross-origin(vite→Tyk 직타격, options_passthrough 로 이 핸들러가 preflight 응답)
// 에서 브라우저가 본요청을 차단한다. Content-Type 은 simple 이지만 명시.
func withCORS(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization,Content-Type,X-Request-Id,X-Correlation-Id,X-Presence-Token")
		// RFC 9470 step-up: critical 부족 시 authorize 가 403 + `WWW-Authenticate: insufficient_scope` 를 발행하고
		// 브라우저 SDK(fetchWithStepUp)가 이 헤더를 읽어 승격 모달→elevate→재시도한다. 비-simple 응답 헤더라
		// cross-origin 에선 Expose-Headers 에 명시해야 JS 가 읽을 수 있다(누락 시 챌린지 미감지→모달 미표시→403 직노출).
		w.Header().Set("Access-Control-Expose-Headers", "WWW-Authenticate")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		h(w, r)
	}
}

// handleMemberProfiles serves the household member-profile routes (D26 #6 · svc-gateway.md 프로필):
//
//	GET     /api/member-profiles            admin:*           전 세대원 프로필 목록(caregiver B)
//	GET·PUT /api/member-profiles/{user_id}  admin:* OR self   단일 세대원 프로필 조회·편집
//	GET·PUT /api/member-profiles/me         self (=self id)   본인 프로필 self-service
//
// 정본=aib-auth. Gateway는 scope 게이트(admin:*/self) 통과 후에만 자체 S2S로
// /internal/users/{id}/profile GET/PUT(B3)을 호출하고 state:home:profiles에 write-through 미러한다
// (/admin/* 아님 — service 토큰 거부, auth.md §2.9 B3). 월패드 기기 세션은 admin:*·self 어느 쪽도
// 아니라 구조적 제외(§9-A 마스킹).
func (s *GatewayServer) handleMemberProfiles(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/member-profiles"), "/")

	// 목록: GET /api/member-profiles — admin:* 전용.
	if rest == "" {
		if r.Method != http.MethodGet {
			http.Error(w, "405 Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		if _, ok := s.authorize(w, r, "admin:*"); !ok {
			return
		}
		profiles, err := s.s2sClient.ListMemberProfiles(r.Context())
		if err != nil {
			log.Error("Failed to list member profiles", "err", err)
			http.Error(w, "500 Internal Server Error: member profiles unavailable", http.StatusInternalServerError)
			return
		}
		jsonResponse(w, http.StatusOK, map[string]any{"profiles": profiles})
		return
	}

	// 단일: GET·PUT /api/member-profiles/{user_id|me} — admin:* OR self.
	session, err := s.authenticate(r)
	if err != nil {
		http.Error(w, "401 Unauthorized", http.StatusUnauthorized)
		return
	}
	targetID := rest
	if targetID == "me" {
		targetID = session.ID // 월패드 기기 세션은 ID="" → self 불성립 → 아래 게이트에서 403
	}
	// 경로 끝 세그먼트만 user_id로 받는다 — 추가 `/`(예: /{id}/extra·traversal)는 S2S URL을 오염시키므로 거부.
	if strings.Contains(targetID, "/") {
		http.Error(w, "400 Bad Request: invalid user_id", http.StatusBadRequest)
		return
	}
	isAdmin := containsString(session.Scopes, "admin:*")
	isSelf := session.ID != "" && session.ID == targetID
	if !isAdmin && !isSelf {
		log.Warn("member-profile access denied", "caller", session.ID, "target", targetID)
		http.Error(w, "403 Forbidden: admin:* or self required", http.StatusForbidden)
		return
	}
	if targetID == "" {
		http.Error(w, "400 Bad Request: user_id required", http.StatusBadRequest)
		return
	}

	switch r.Method {
	case http.MethodGet:
		raw, err := s.s2sClient.GetUserProfile(r.Context(), targetID)
		if err != nil {
			s.writeProfileError(w, "fetch", targetID, err)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(raw)
	case http.MethodPut:
		var body struct {
			ProfileData map[string]any `json:"profile_data"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.ProfileData == nil {
			http.Error(w, "400 Bad Request: profile_data is required", http.StatusBadRequest)
			return
		}
		// B3 coarse merge(키 제공=덮어쓰기, nil 값=삭제, 미지정=유지) + state:home:profiles write-through(#1).
		raw, err := s.s2sClient.UpdateUserProfile(r.Context(), targetID, body.ProfileData)
		if err != nil {
			s.writeProfileError(w, "update", targetID, err)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(raw)
		// L2 — 프로필 변경(특히 accounts.{telegram,discord}·quiet_hours)을 전 서비스에 통지:
		// messenger 역색인 재구성·agent self-heal 트리거. write-through 가 messenger_routing 을
		// 이미 미러링했으므로 소비자는 이 발행을 받고 즉시 재조회한다. best-effort(실패해도 PUT 응답 무영향).
		// db 미초기화(테스트·degraded) 시 스냅샷 조회를 건너뛴다 — 발행은 db+redis 동반 기동 전제.
		if s.db != nil {
			if err := TriggerProfileUpdateEvent(r.Context(), s.db); err != nil {
				log.Warn("profile_updated publish after member-profile update failed", "target", targetID, "err", err)
			}
		}
	case http.MethodDelete:
		// (a) M7 계정 삭제 후 미러 정리 — admin:* 전용. admin.deleteUser(SDK 직접)는 Gateway 미관측이라
		// 웹이 이 멱등 purge로 state:home:profiles·messenger_routing·presence + presence_devices 고아를
		// 정리한다(DESIGN D19 §5·§7). aib-auth 계정 삭제 자체가 아님(미러 정리 backstop) → self(비-admin)
		// 거부: 계정 삭제 정리는 caregiver(admin:*) 권한이다.
		if !isAdmin {
			http.Error(w, "403 Forbidden: admin:* required", http.StatusForbidden)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		s.purgeMemberMirror(ctx, targetID)
		// L2 정합 — messenger_routing HDEL은 역색인 재구성을 자동 트리거하지 않는다(소비자 routing.py는
		// profile_updated 에만 HGETALL REPLACE). PUT 경로와 동형으로 발행해 삭제된 user의
		// (provider,external_id)→user 역색인 엔트리를 드롭(고스트 라우팅 차단). best-effort·db nil 가드.
		if s.db != nil {
			if err := TriggerProfileUpdateEvent(ctx, s.db); err != nil {
				log.Warn("profile_updated publish after member delete failed", "target", targetID, "err", err)
			}
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "405 Method Not Allowed", http.StatusMethodNotAllowed)
	}
}

// purgeMemberMirror removes every per-user mirror Gateway holds for a deleted household member
// (a, DESIGN D19 §5·§7): state:home:profiles · messenger_routing · presence Hash 필드 +
// presence_devices 행. 멱등 — 대상 부재 시 HDEL=0·DELETE=0 rows, 에러 아님. nil Redis/db는
// degraded skip(방어적). aib-auth 정본 삭제(anonymize)는 web Browser SDK 직접이고, 이건 그 뒤
// Gateway 캐시 정합을 맞추는 promptness purge(정합 backstop=재미러 status 게이트 (b)).
func (s *GatewayServer) purgeMemberMirror(ctx context.Context, userID string) {
	if GlobalRedis != nil && GlobalRedis.client != nil {
		for _, key := range []string{
			"omnihub:state:home:profiles",
			"omnihub:state:home:messenger_routing",
			presenceStateKey,
		} {
			if err := GlobalRedis.client.HDel(ctx, key, userID).Err(); err != nil {
				log.Warn("purge member mirror HDEL failed", "key", key, "user", userID, "err", err)
			}
		}
	}
	if s.db != nil {
		if _, err := s.db.ExecContext(ctx, `DELETE FROM presence_devices WHERE user_id = ?`, userID); err != nil {
			log.Warn("purge presence_devices failed", "user", userID, "err", err)
		}
	}
	log.Info("purged member mirror after account delete", "user", userID, "event", "member.purged")
}

// commissionEvent maps a commissioning result to the canonical event tag (logging.md taxonomy):
// success → device.commissioned, failure → device.commission_failed (event ⊥ level).
func commissionEvent(success bool) string {
	if success {
		return "device.commissioned"
	}
	return "device.commission_failed"
}

// writeProfileError maps an aib-auth S2S upstream error to a faithful HTTP response (e.g.
// user_not_found → 404), else a 502. Domain codes are preserved so the caller can branch.
func (s *GatewayServer) writeProfileError(w http.ResponseWriter, op, target string, err error) {
	if se, ok := auth_s2s.AsS2sError(err); ok {
		log.Warn("member-profile "+op+" upstream error", "target", target, "code", se.Code, "status", se.StatusCode)
		jsonResponse(w, se.StatusCode, map[string]any{"error": se.Code, "message": se.Message})
		return
	}
	log.Error("member-profile "+op+" failed", "target", target, "err", err)
	http.Error(w, "502 Bad Gateway: profile "+op+" failed", http.StatusBadGateway)
}

// handleSpaces processes CRUD requests for home spaces (spaces)
func (s *GatewayServer) handleSpaces(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	switch r.Method {
	case http.MethodGet:
		// resident clearance (omnihub:resident)
		if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
			return
		}

		clientETag := r.Header.Get("If-None-Match")
		if data, etag, valid := s.spacesCache.get(); valid {
			w.Header().Set("ETag", etag)
			if clientETag == etag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_, _ = w.Write(data)
			return
		}

		snapshot, err := GetHomeProfileSnapshot(ctx, s.db)
		if err != nil {
			log.Error("Failed to fetch spaces snapshot", "err", err)
			http.Error(w, "Failed to retrieve spaces list", http.StatusInternalServerError)
			return
		}

		data, _ := json.Marshal(snapshot.Spaces)
		etag := computeETag(data)
		s.spacesCache.set(data, etag)
		w.Header().Set("ETag", etag)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(data)

	case http.MethodPost:
		// resident clearance (omnihub:resident)
		if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
			return
		}

		var body struct {
			Name string `json:"name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Name == "" {
			http.Error(w, "Bad Request: name is required", http.StatusBadRequest)
			return
		}

		// id 는 서버가 생성한다(불투명·안정 — 자동화·기기가 space_id 를 참조하므로 이름
		// 변경에도 불변, D19 §5 갭B). 클라가 보낸 id 는 무시한다(서버 권위). 매 POST 는
		// append-only(중복 이름 허용) — 마법사 재진입 멱등은 클라 reconcile(GET→리스트→
		// 낱개 POST/DELETE) 책임(frontend.md §11-12).
		id := "space-" + uuid.NewString()

		if err := CreateSpaceTx(ctx, s.db, id, body.Name); err != nil {
			log.Error("CreateSpaceTx failed", "err", err)
			http.Error(w, "Transaction failed: "+err.Error(), http.StatusInternalServerError)
			return
		}
		s.spacesCache.invalidate()

		jsonResponse(w, http.StatusCreated, map[string]string{"status": "space created", "id": id})

	case http.MethodPut:
		// resident clearance (omnihub:resident)
		if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
			return
		}

		parts := strings.Split(r.URL.Path, "/")
		if len(parts) < 4 || parts[3] == "" {
			http.Error(w, "Bad Request: space_id path variable is required", http.StatusBadRequest)
			return
		}
		spaceID := parts[3]

		var body struct {
			Name string `json:"name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Name == "" {
			http.Error(w, "Bad Request: name is required", http.StatusBadRequest)
			return
		}

		err := UpdateSpaceTx(ctx, s.db, spaceID, body.Name)
		if errors.Is(err, ErrSpaceNotFound) {
			http.Error(w, "Not Found: space does not exist", http.StatusNotFound)
			return
		}
		if err != nil {
			log.Error("UpdateSpaceTx failed", "space_id", spaceID, "err", err)
			http.Error(w, "Transaction failed: "+err.Error(), http.StatusInternalServerError)
			return
		}
		s.spacesCache.invalidate()

		jsonResponse(w, http.StatusOK, map[string]string{"status": "space updated"})

	case http.MethodDelete:
		// critical: 공간 삭제는 복구 불가 — omnihub:critical scope (elevation 필요)
		if _, ok := s.authorize(w, r, "omnihub:critical"); !ok {
			return
		}

		parts := strings.Split(r.URL.Path, "/")
		if len(parts) < 4 || parts[3] == "" {
			http.Error(w, "Bad Request: space_id path variable is required", http.StatusBadRequest)
			return
		}
		spaceID := parts[3]

		err := DeleteSpaceTx(ctx, s.db, spaceID)
		if errors.Is(err, ErrSpaceHasDevices) {
			// G1 가드: 배정 기기가 남은 공간 — 먼저 재배정 요구(§13-6 불변식).
			http.Error(w, "Conflict: reassign devices to another space before deleting", http.StatusConflict)
			return
		}
		if err != nil {
			log.Error("DeleteSpaceTx failed", "space_id", spaceID, "err", err)
			http.Error(w, "Transaction failed: "+err.Error(), http.StatusInternalServerError)
			return
		}
		s.spacesCache.invalidate()

		jsonResponse(w, http.StatusOK, map[string]string{"status": "space deleted"})

	default:
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
	}
}

// handleFloorplan — 평면도 geometry JSON 문서 CRUD (§13-6, JSON 전용). 인가 = 전부 resident
// (평면도=순수 enhancement·그리드 폴백 상존·재작도 용이라 삭제도 저위험 → critical 불요).
func (s *GatewayServer) handleFloorplan(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	switch r.Method {
	case http.MethodGet:
		if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
			return
		}
		data, version, found, err := GetFloorplan(ctx, s.db)
		if err != nil {
			log.Error("GetFloorplan failed", "err", err)
			http.Error(w, "Failed to retrieve floorplan", http.StatusInternalServerError)
			return
		}
		if !found {
			http.Error(w, "Not Found: no floorplan", http.StatusNotFound) // 프론트는 그리드/빈 캔버스 폴백
			return
		}
		// data 는 이미 JSON 문자열 → RawMessage 로 실어 이중 인코딩(string-in-string) 회피. 계약: res.data = CartesianData.
		jsonResponse(w, http.StatusOK, struct {
			Data    json.RawMessage `json:"data"`
			Version int             `json:"version"`
		}{Data: json.RawMessage(data), Version: version})

	case http.MethodPut:
		if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 2<<20) // 2MB 상한
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "Bad Request: body too large or unreadable", http.StatusBadRequest)
			return
		}
		// 경량 검증: JSON 객체 + canvas 치수 sane(유한·양수·과대 거부). 참조 무결성(point-id 존재)은 검증 안 함(편집기가 유효 문서 방출).
		var shape struct {
			Width  float64 `json:"width"`
			Height float64 `json:"height"`
		}
		if err := json.Unmarshal(raw, &shape); err != nil {
			http.Error(w, "Bad Request: invalid floorplan JSON", http.StatusBadRequest)
			return
		}
		if !(shape.Width > 0 && shape.Width < 10000 && shape.Height > 0 && shape.Height < 10000) {
			http.Error(w, "Bad Request: width/height must be finite meters in (0, 10000)", http.StatusBadRequest)
			return
		}
		version, err := PutFloorplan(ctx, s.db, string(raw))
		if err != nil {
			log.Error("PutFloorplan failed", "err", err)
			http.Error(w, "Transaction failed: "+err.Error(), http.StatusInternalServerError)
			return
		}
		publishFloorplanChanged(ctx, FloorplanChangedMsg{Type: "floorplan_changed", Scope: "geometry", Version: version, Action: "save"})
		jsonResponse(w, http.StatusOK, map[string]any{"status": "floorplan saved", "version": version})

	case http.MethodDelete:
		if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
			return
		}
		if err := DeleteFloorplan(ctx, s.db); err != nil {
			log.Error("DeleteFloorplan failed", "err", err)
			http.Error(w, "Transaction failed: "+err.Error(), http.StatusInternalServerError)
			return
		}
		publishFloorplanChanged(ctx, FloorplanChangedMsg{Type: "floorplan_changed", Scope: "geometry", Action: "delete"})
		jsonResponse(w, http.StatusOK, map[string]string{"status": "floorplan deleted"})

	default:
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
	}
}

// handlePlacement — 기기(node) 핀 좌표 PUT/DELETE (§13-6). 경로 = /api/devices/{node}/placement,
// handleDevices 에서 위임. 인가 = resident. space_id 는 건드리지 않는다(정합성 규약: placement=시각 오버레이).
func (s *GatewayServer) handlePlacement(w http.ResponseWriter, r *http.Request, nodeID string) {
	ctx := r.Context()
	if nodeID == "" {
		http.Error(w, "Bad Request: node_id is required", http.StatusBadRequest)
		return
	}

	switch r.Method {
	case http.MethodPut:
		if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
			return
		}
		var body struct {
			X *float64 `json:"x"` // 포인터 — 0(유효 좌표) vs 누락 구분
			Y *float64 `json:"y"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.X == nil || body.Y == nil {
			http.Error(w, "Bad Request: x and y are required", http.StatusBadRequest)
			return
		}
		x, y := *body.X, *body.Y
		if !(x >= 0 && x < 10000 && y >= 0 && y < 10000) { // 미터·sane 범위(NaN/Inf 거부)
			http.Error(w, "Bad Request: x/y must be finite meters in [0, 10000)", http.StatusBadRequest)
			return
		}
		if err := PutPlacement(ctx, s.db, nodeID, x, y); err != nil {
			log.Error("PutPlacement failed", "node_id", nodeID, "err", err)
			http.Error(w, "Transaction failed: "+err.Error(), http.StatusInternalServerError)
			return
		}
		publishFloorplanChanged(ctx, FloorplanChangedMsg{Type: "floorplan_changed", Scope: "placement", NodeID: nodeID, Action: "set"})
		jsonResponse(w, http.StatusOK, map[string]string{"status": "placement saved"})

	case http.MethodDelete:
		if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
			return
		}
		if err := DeletePlacement(ctx, s.db, nodeID); err != nil {
			log.Error("DeletePlacement failed", "node_id", nodeID, "err", err)
			http.Error(w, "Transaction failed: "+err.Error(), http.StatusInternalServerError)
			return
		}
		publishFloorplanChanged(ctx, FloorplanChangedMsg{Type: "floorplan_changed", Scope: "placement", NodeID: nodeID, Action: "remove"})
		jsonResponse(w, http.StatusOK, map[string]string{"status": "placement removed"})

	default:
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
	}
}

// handlePlacements — 세대 전체 기기 핀 좌표 GET (§13-6). 인가 = resident.
// geometry(GET /api/floorplan)와 분리된 read surface — placement-scope live-bound 신호 시 geometry
// 재-fetch 없이 핀만 갱신(churn 격리). 응답 = {placements:[{node_id,x,y}]}(없으면 빈 배열 → 그리드 폴백).
func (s *GatewayServer) handlePlacements(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
		return
	}
	placements, err := GetAllPlacements(r.Context(), s.db)
	if err != nil {
		log.Error("GetAllPlacements failed", "err", err)
		http.Error(w, "Failed to retrieve placements", http.StatusInternalServerError)
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{"placements": placements})
}

// handleDevices retrieves unified list (Assigned SQLite + Unassigned Redis) and performs allocations
func (s *GatewayServer) handleDevices(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	// M7 게스트 출입: /api/devices/{node}/guest-access[/{user_index}] 위임
	dparts := strings.Split(strings.TrimSuffix(r.URL.Path, "/"), "/")
	if len(dparts) >= 5 && dparts[4] == "guest-access" {
		userIdx := ""
		if len(dparts) >= 6 {
			userIdx = dparts[5]
		}
		s.handleGuestAccess(w, r, dparts[3], userIdx)
		return
	}

	// 평면도 핀 좌표: /api/devices/{node}/placement (PUT 저장 / DELETE 제거) 위임 — §13-6.
	// assign 경로(PUT /api/devices/{node}/{ep})보다 먼저 분기해야 함(dparts[4] 가 숫자 ep 가 아닌 "placement").
	if len(dparts) >= 5 && dparts[4] == "placement" {
		s.handlePlacement(w, r, dparts[3])
		return
	}

	switch r.Method {
	case http.MethodGet:
		// resident clearance (omnihub:resident)
		if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
			return
		}

		clientETag := r.Header.Get("If-None-Match")
		if data, etag, valid := s.devicesCache.get(); valid {
			w.Header().Set("ETag", etag)
			if clientETag == etag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_, _ = w.Write(data)
			return
		}

		// 1. Fetch assigned registrations from SQLite
		snapshot, err := GetHomeProfileSnapshot(ctx, s.db)
		if err != nil {
			log.Error("Failed to fetch assigned devices", "err", err)
			http.Error(w, "Failed to retrieve devices", http.StatusInternalServerError)
			return
		}

		// 2. Fetch unassigned devices cached in 제어망 Redis (state:device:unassigned, Matter 소유)
		redisCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		unassignedMap, err := GlobalRedis.client.HGetAll(redisCtx, RedisKeyUnassignedDevice).Result()
		cancel()
		if err != nil {
			log.Warn("Failed to retrieve unassigned devices from Redis cache", "err", err)
		}

		type UnassignedDeviceDetail struct {
			NodeID   string `json:"node_id"`
			Metadata any    `json:"metadata"`
		}

		var unassignedList []UnassignedDeviceDetail
		for nodeID, rawJSON := range unassignedMap {
			var parsed any
			_ = json.Unmarshal([]byte(rawJSON), &parsed)
			unassignedList = append(unassignedList, UnassignedDeviceDetail{NodeID: nodeID, Metadata: parsed})
		}

		data, _ := json.Marshal(map[string]any{
			"assigned":   snapshot.DeviceRegistrations,
			"unassigned": unassignedList,
		})
		etag := computeETag(data)
		s.devicesCache.set(data, etag)
		w.Header().Set("ETag", etag)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(data)

	case http.MethodPut:
		// resident clearance (omnihub:resident) — 기기 라벨/공간 부분 갱신(partial). label·space_id 독립 운영:
		//   {label}=라벨만(공간 유지/없으면 미지정·제어 가능) · {space_id}=공간만(라벨 유지·이동) · 둘 다=온보딩.
		// Expected path format: /api/devices/{node_id}/{ep}
		if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
			return
		}

		parts := strings.Split(r.URL.Path, "/")
		if len(parts) < 5 || parts[3] == "" || parts[4] == "" {
			http.Error(w, "Bad Request: node_id and ep path variables are required", http.StatusBadRequest)
			return
		}
		nodeID := parts[3]
		var ep int32
		if _, err := fmt.Sscanf(parts[4], "%d", &ep); err != nil {
			http.Error(w, "Bad Request: ep must be a numeric integer", http.StatusBadRequest)
			return
		}

		// 포인터로 "미제공" vs "빈값" 구분. 미제공 필드는 기존 등록값 유지.
		var body struct {
			Label   *string `json:"label"`
			SpaceID *string `json:"space_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || (body.Label == nil && body.SpaceID == nil) {
			http.Error(w, "Bad Request: label 또는 space_id 중 하나 이상이 필요합니다", http.StatusBadRequest)
			return
		}
		if body.Label != nil && *body.Label == "" {
			http.Error(w, "Bad Request: label 은 빈 값일 수 없습니다", http.StatusBadRequest)
			return
		}

		// 부분 병합: 누락 필드는 현재 등록값 유지(미등록이면 빈값). space_id="" 는 의도적 미지정(이동/해제).
		var curLabel, curSpace string
		_ = s.db.QueryRowContext(ctx, "SELECT label, space_id FROM device_registrations WHERE node_id = ? AND ep = ?", nodeID, ep).Scan(&curLabel, &curSpace)
		mergedLabel := curLabel
		if body.Label != nil {
			mergedLabel = *body.Label
		}
		mergedSpace := curSpace
		if body.SpaceID != nil {
			mergedSpace = *body.SpaceID
		}

		err := AssignDeviceTx(ctx, s.db, nodeID, ep, mergedLabel, mergedSpace)
		if err != nil {
			log.Error("AssignDeviceTx failed", "node_id", nodeID, "ep", ep, "err", err)
			http.Error(w, "Transaction failed: "+err.Error(), http.StatusInternalServerError)
			return
		}
		s.devicesCache.invalidate()
		publishDeviceRegistryChanged(ctx)

		// 배정 시 centroid 핀 자동배치(§12-3 A·§594 ④, 모바일 옵션 A): 공간 배정이고(space_id 명시·비빈값)
		// placement 부재 & 그 공간에 평면도 방 존재 → 방 중심에 핀 자동 생성. best-effort(배정은 이미 성공).
		if body.SpaceID != nil && mergedSpace != "" {
			s.autoPlaceAtCentroid(ctx, nodeID, mergedSpace)
		}

		jsonResponse(w, http.StatusOK, map[string]string{"status": "device assigned successfully"})

	case http.MethodDelete:
		// critical: 기기 삭제는 복구 불가 — omnihub:critical scope (elevation 필요)
		// Expected path format: /api/devices/{node_id}
		if _, ok := s.authorize(w, r, "omnihub:critical"); !ok {
			return
		}

		parts := strings.Split(r.URL.Path, "/")
		if len(parts) < 4 || parts[3] == "" {
			http.Error(w, "Bad Request: node_id is required", http.StatusBadRequest)
			return
		}
		nodeID := parts[3]

		err := DeleteDeviceTx(ctx, s.db, nodeID)
		if err != nil {
			log.Error("DeleteDeviceTx failed", "node_id", nodeID, "err", err)
			http.Error(w, "Transaction failed: "+err.Error(), http.StatusInternalServerError)
			return
		}
		s.devicesCache.invalidate()

		jsonResponse(w, http.StatusOK, map[string]string{"status": "device registrations removed"})

	default:
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
	}
}

// handleCommission acts as an edge proxy to trigger Matter commissioning asynchronously (DM2)
func (s *GatewayServer) handleCommission(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}

	// resident: 커미셔닝은 2026-06-22 critical→resident 하향(갭D). critical 5분 승급 토큰이
	// 느린·재시도 빈번한 커미셔닝 도중 만료되는 실패 모드 회피 + 커미셔닝=additive 저위험.
	// 나머지 4종(DELETE 기기·공간·게스트PIN·deprovision)은 critical 유지. 정본 auth.md §2.5·DESIGN D9 §2.
	if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
		return
	}

	var body struct {
		PairingCode string `json:"pairing_code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.PairingCode == "" {
		http.Error(w, "Bad Request: pairing_code is required", http.StatusBadRequest)
		return
	}

	if s.matterClient == nil {
		log.Error("Matter gRPC client was not initialized")
		http.Error(w, "Matter Service unavailable: connection failed during gateway startup", http.StatusServiceUnavailable)
		return
	}

	// Call Matter Service gRPC Commission API with 5s timeout (D8)
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	resp, err := s.matterClient.Commission(ctx, &pbMatter.CommissionRequest{PairingCode: body.PairingCode})
	if err != nil {
		log.Error("MatterService.Commission gRPC call failed", "err", err, "event", "device.commission_failed")
		http.Error(w, fmt.Sprintf("Matter Commission call failed: %v", err), http.StatusBadGateway)
		return
	}

	if !resp.Ok {
		http.Error(w, "Commission command rejected by Matter Controller", http.StatusInternalServerError)
		return
	}

	// Return 202 Accepted (DM2)
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"status":  "commissioning_started",
		"details": "Commissioning initiated. Results will propagate asynchronously via Redis Pub/Sub events.",
	})
}

// matterErrToHTTP maps a Matter gRPC call failure to a refined HTTP status (X3, ipc §8.4).
// 호출 실패가 곧 게이트(헬스 선검사 없음·TOCTOU 회피): dead=UNAVAILABLE 즉시 / hung=DEADLINE → 503.
func matterErrToHTTP(err error) int {
	if st, ok := status.FromError(err); ok {
		switch st.Code() {
		case codes.Unavailable, codes.DeadlineExceeded:
			return http.StatusServiceUnavailable
		}
	}
	return http.StatusBadGateway
}

// handleControl routes a manual single-device control command directly to Matter
// (Agent 미경유, caller="user" — flow-device-event §2 / D21-11). Matter↓ 시 정제 503(X3).
func (s *GatewayServer) handleControl(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
		return
	}
	var body struct {
		NodeID        string         `json:"node_id"`
		EP            int32          `json:"ep"`
		CL            int32          `json:"cl"`
		Command       string         `json:"command"`
		Value         map[string]any `json:"value"`
		TransactionID string         `json:"transaction_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.NodeID == "" || body.Command == "" {
		http.Error(w, "Bad Request: node_id and command are required", http.StatusBadRequest)
		return
	}
	if s.matterClient == nil {
		http.Error(w, "Matter Service unavailable", http.StatusServiceUnavailable)
		return
	}

	params, _ := structpb.NewStruct(body.Value)
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	ctx = metadata.NewOutgoingContext(ctx, metadata.Pairs(
		"caller", "user",
		"x-request-id", r.Header.Get("X-Request-Id"),
		"x-correlation-id", r.Header.Get("X-Correlation-Id"),
	))

	resp, err := s.matterClient.InvokeCommand(ctx, &pbMatter.InvokeCommandRequest{
		NodeId: body.NodeID, Ep: body.EP, Cl: body.CL, Command: body.Command,
		Params: params, TransactionId: body.TransactionID,
	})
	if err != nil {
		log.Error("Control InvokeCommand failed", "node_id", body.NodeID, "err", err)
		http.Error(w, fmt.Sprintf("Matter control failed: %v", err), matterErrToHTTP(err))
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{"ok": resp.Ok, "error": resp.Error, "queued": resp.Queued})
}

// handleGuestAccess proxies DoorLock guest time-limited access to Matter (M7, 인가 G1 critical).
//
//	POST   /api/devices/{node}/guest-access             → GrantGuestAccess (PIN 응답으로만 반환)
//	DELETE /api/devices/{node}/guest-access/{user_index} → RevokeGuestAccess
func (s *GatewayServer) handleGuestAccess(w http.ResponseWriter, r *http.Request, nodeID, userIndexStr string) {
	if _, ok := s.authorize(w, r, "omnihub:critical"); !ok {
		return
	}
	if nodeID == "" {
		http.Error(w, "Bad Request: node_id required", http.StatusBadRequest)
		return
	}
	if s.matterClient == nil {
		http.Error(w, "Matter Service unavailable", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	switch r.Method {
	case http.MethodPost:
		var body struct {
			EP        int32  `json:"ep"`
			GuestName string `json:"guest_name"`
			StartTs   int64  `json:"start_ts"`
			EndTs     int64  `json:"end_ts"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.GuestName == "" || body.StartTs == 0 || body.EndTs == 0 {
			http.Error(w, "Bad Request: guest_name, start_ts, end_ts are required", http.StatusBadRequest)
			return
		}
		if body.EP == 0 {
			body.EP = 1
		}
		resp, err := s.matterClient.GrantGuestAccess(ctx, &pbMatter.GrantGuestAccessRequest{
			NodeId: nodeID, Ep: body.EP, GuestName: body.GuestName, StartTs: body.StartTs, EndTs: body.EndTs,
		})
		if err != nil {
			log.Error("GrantGuestAccess failed", "node_id", nodeID, "err", err, "event", "guest.grant_failed")
			http.Error(w, fmt.Sprintf("GrantGuestAccess failed: %v", err), matterErrToHTTP(err))
			return
		}
		jsonResponse(w, http.StatusOK, map[string]any{
			"ok": resp.Ok, "error": resp.Error, "pin": resp.Pin,
			"user_index": resp.UserIndex, "credential_index": resp.CredentialIndex, "year_day_index": resp.YearDayIndex,
		})

	case http.MethodDelete:
		if userIndexStr == "" {
			http.Error(w, "Bad Request: user_index required", http.StatusBadRequest)
			return
		}
		var userIndex int32
		if _, err := fmt.Sscanf(userIndexStr, "%d", &userIndex); err != nil {
			http.Error(w, "Bad Request: user_index must be numeric", http.StatusBadRequest)
			return
		}
		var ep int32 = 1
		if epq := r.URL.Query().Get("ep"); epq != "" {
			_, _ = fmt.Sscanf(epq, "%d", &ep)
		}
		resp, err := s.matterClient.RevokeGuestAccess(ctx, &pbMatter.RevokeGuestAccessRequest{
			NodeId: nodeID, Ep: ep, UserIndex: userIndex,
		})
		if err != nil {
			log.Error("RevokeGuestAccess failed", "node_id", nodeID, "err", err, "event", "guest.revoke_failed")
			http.Error(w, fmt.Sprintf("RevokeGuestAccess failed: %v", err), matterErrToHTTP(err))
			return
		}
		jsonResponse(w, http.StatusOK, map[string]any{"ok": resp.Ok, "error": resp.Error})

	default:
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
	}
}

// handleHealthServices aggregates self-heartbeat liveness for human display
// (거주자 상태판 — 기계 게이팅 아님; Agent는 sys:health 직접 폴링).
// 정본: ipc-contracts §8.3 / redis-keys §8.
//   - 열거 = 고정 코어(agent·matter·scheduler) ∪ HKEYS sys:services (dedup, SCAN 회피).
//   - gateway·agent는 sys:services 미등록(엣지·허브) → gateway는 응답 가능=self up.
//   - 각 sys:health:{name} pipelined EXISTS.
//   - overall 롤업: 필수 3종(agent·matter·scheduler)↓=down / 그 외(ext-tools·확장)↓=degraded / 전부=healthy.
func (s *GatewayServer) handleHealthServices(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s.coreHealthSummary(ctx))
}

// coreHealthSummary aggregates self-heartbeat liveness for the core services (∪ 등록 확장)
// into a display rollup (svc-gateway §8.3): {services:{name:bool}, overall}. gateway=self
// (응답 가능=생존). required core = agent·matter·scheduler(down 1+ → overall "down"), 확장만
// 죽으면 "degraded". Best-effort·nil-safe: Redis 미구성/nil이면 services={gateway:true},
// overall="unknown"을 반환해 호출자(특히 keyless setup/status)가 실패하지 않게 한다.
func (s *GatewayServer) coreHealthSummary(ctx context.Context) map[string]any {
	statuses := map[string]bool{"gateway": true} // self: 응답 가능 = 생존
	if GlobalRedis == nil || GlobalRedis.client == nil {
		return map[string]any{"services": statuses, "overall": "unknown"}
	}

	svcs := []string{"agent", "matter", "scheduler"}
	seen := map[string]bool{"agent": true, "matter": true, "scheduler": true, "gateway": true}
	if extKeys, err := GlobalRedis.client.HKeys(ctx, "omnihub:sys:services").Result(); err == nil {
		for _, k := range extKeys {
			if !seen[k] {
				svcs = append(svcs, k)
				seen[k] = true
			}
		}
	}
	for k, v := range health.Statuses(ctx, GlobalRedis.client, svcs) {
		statuses[k] = v
	}
	statuses["gateway"] = true

	// overall 롤업 (§8.3)
	required := map[string]bool{"agent": true, "matter": true, "scheduler": true}
	down, degraded := false, false
	for name, alive := range statuses {
		if alive {
			continue
		}
		if required[name] {
			down = true
		} else {
			degraded = true
		}
	}
	overall := "healthy"
	if down {
		overall = "down"
	} else if degraded {
		overall = "degraded"
	}
	return map[string]any{"services": statuses, "overall": overall}
}

// -----------------------------------------------------------------------------
// SafeWebSocket serializes ALL writes through a single writer goroutine (writePump):
// 모든 producer(broadcast·toast·chat 스트림·sync)는 버퍼 send 채널로 enqueue만 하고,
// 오직 writePump만 conn.WriteMessage를 호출한다(단일 writer, svc-gateway.md §165-173).
// 느린 클라이언트로 버퍼가 차면 해당 연결만 종료해 producer를 블로킹하지 않는다(backpressure §172).
var errWSClosed = errors.New("websocket connection closing")

type wsFrame struct {
	mtype int
	data  []byte
}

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

// automationErrToHTTP maps an Agent automation gRPC failure to a refined HTTP status.
// 검증 실패(트리거·commands·severity)=400, 룰 부재=404, 그 외(연결·내부)=502.
func automationErrToHTTP(err error) int {
	if st, ok := status.FromError(err); ok {
		switch st.Code() {
		case codes.InvalidArgument:
			return http.StatusBadRequest
		case codes.NotFound:
			return http.StatusNotFound
		}
	}
	return http.StatusBadGateway
}

// handleChatSessions proxies GET /api/chat/sessions → Agent ListChatSessions (D29).
// 본인 격리(§29.1): user_id 는 클라가 지정하지 않는다 — 세션 user.id 를 서버측 강제 주입한다.
func (s *GatewayServer) handleChatSessions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "405 Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	sess, ok := s.authorize(w, r, "omnihub:resident")
	if !ok {
		return
	}
	rpcCtx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	resp, err := s.agentClient.ListChatSessions(rpcCtx, &pbAgent.ListChatSessionsRequest{
		UserId: sess.ID, // 토큰 신원 주입 — 클라 전달값 무시
		Limit:  50,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	jsonResponse(w, http.StatusOK, resp.Sessions)
}

// handleChatHistory proxies GET /api/chat/history?session_id=… → Agent GetChatHistory (D29).
// 본인 격리(§29.1): user_id 서버측 주입 → 타인 session_id 는 빈 결과(LIKE/thread_id 게이트).
func (s *GatewayServer) handleChatHistory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "405 Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	sess, ok := s.authorize(w, r, "omnihub:resident")
	if !ok {
		return
	}
	sessionID := r.URL.Query().Get("session_id")
	if sessionID == "" {
		http.Error(w, "400 Bad Request: session_id required", http.StatusBadRequest)
		return
	}
	rpcCtx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	resp, err := s.agentClient.GetChatHistory(rpcCtx, &pbAgent.GetChatHistoryRequest{
		UserId:    sess.ID, // 토큰 신원 주입 — 클라 전달값 무시
		SessionId: sessionID,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	jsonResponse(w, http.StatusOK, resp.Messages)
}

// handleAutomationRules proxies CRUD for automation rules to Agent gRPC.
// Routes: GET/POST /api/automation/rules · PUT(전체 편집)/PATCH(토글)/DELETE /api/automation/rules/{id}
func (s *GatewayServer) handleAutomationRules(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	// Extract optional rule_id from path (/api/automation/rules/{id})
	parts := strings.Split(strings.TrimSuffix(r.URL.Path, "/"), "/")
	var ruleID string
	if len(parts) >= 5 && parts[4] != "" {
		ruleID = parts[4]
	}

	switch r.Method {
	case http.MethodGet:
		if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
			return
		}
		rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		resp, err := s.agentClient.ListAutomationRules(rpcCtx, &pbAgent.ListAutomationRulesRequest{})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		jsonResponse(w, http.StatusOK, resp.Rules)

	case http.MethodPost:
		// 폼(웹) 생성 — 액션 3종(control/notify/direct_control). actor=세션 user_id(created_by, 작성자 표시).
		// 필드 검증(트리거·direct_control commands·severity/audience)은 Agent 정본 경로에 위임(INVALID_ARGUMENT→400).
		sess, ok := s.authorize(w, r, "omnihub:resident")
		if !ok {
			return
		}
		var body struct {
			Name          string `json:"name"`
			TriggerEvents string `json:"trigger_events"`
			ActionType    string `json:"action_type"`
			Action        string `json:"action"`
			Severity      string `json:"severity"`
			Audience      string `json:"audience"`
			DedupField    string `json:"dedup_field"`
			DedupWindow   int32  `json:"dedup_window"`
			Template      string `json:"template"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Name == "" {
			http.Error(w, "Bad Request: name is required", http.StatusBadRequest)
			return
		}
		rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		rule, err := s.agentClient.CreateAutomationRule(rpcCtx, &pbAgent.CreateAutomationRuleRequest{
			Name: body.Name, TriggerEvents: body.TriggerEvents, ActionType: body.ActionType,
			Action: body.Action, Severity: body.Severity, Audience: body.Audience,
			DedupField: body.DedupField, DedupWindow: body.DedupWindow, Template: body.Template,
			CreatedBy: sess.ID,
		})
		if err != nil {
			http.Error(w, err.Error(), automationErrToHTTP(err))
			return
		}
		jsonResponse(w, http.StatusCreated, rule)

	case http.MethodPut:
		// 폼(웹) 전체 편집 — 부분수정(전달 필드만). action_type·source·seed_key 불변(클래스 변경=삭제+재생성).
		// actor=세션 user_id(updated_by, 마지막 변경자). 필드 검증은 Agent 정본 경로에 위임.
		sess, ok := s.authorize(w, r, "omnihub:resident")
		if !ok {
			return
		}
		if ruleID == "" {
			http.Error(w, "Bad Request: rule_id required", http.StatusBadRequest)
			return
		}
		// 포인터 = 미전달(생략) 구분 → proto optional 로 1:1 매핑(전달된 필드만 수정).
		var body struct {
			Name          *string `json:"name"`
			TriggerEvents *string `json:"trigger_events"`
			Action        *string `json:"action"`
			Severity      *string `json:"severity"`
			Audience      *string `json:"audience"`
			DedupField    *string `json:"dedup_field"`
			DedupWindow   *int32  `json:"dedup_window"`
			Template      *string `json:"template"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "Bad Request", http.StatusBadRequest)
			return
		}
		req := &pbAgent.UpdateAutomationRuleRequest{RuleId: ruleID, UpdatedBy: sess.ID}
		req.Name = body.Name
		req.TriggerEvents = body.TriggerEvents
		req.Action = body.Action
		req.Severity = body.Severity
		req.Audience = body.Audience
		req.DedupField = body.DedupField
		req.DedupWindow = body.DedupWindow
		req.Template = body.Template
		rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		rule, err := s.agentClient.UpdateAutomationRule(rpcCtx, req)
		if err != nil {
			http.Error(w, err.Error(), automationErrToHTTP(err))
			return
		}
		jsonResponse(w, http.StatusOK, rule)

	case http.MethodPatch:
		// enabled 토글 전용(전체 편집은 PUT). actor=세션 user_id(updated_by="마지막 변경").
		sess, ok := s.authorize(w, r, "omnihub:resident")
		if !ok {
			return
		}
		if ruleID == "" {
			http.Error(w, "Bad Request: rule_id required", http.StatusBadRequest)
			return
		}
		var body struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "Bad Request", http.StatusBadRequest)
			return
		}
		rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		rule, err := s.agentClient.ToggleAutomationRule(rpcCtx, &pbAgent.ToggleAutomationRuleRequest{
			RuleId: ruleID, Enabled: body.Enabled, UpdatedBy: sess.ID,
		})
		if err != nil {
			http.Error(w, err.Error(), automationErrToHTTP(err))
			return
		}
		jsonResponse(w, http.StatusOK, rule)

	case http.MethodDelete:
		if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
			return
		}
		if ruleID == "" {
			http.Error(w, "Bad Request: rule_id required", http.StatusBadRequest)
			return
		}
		rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		_, err := s.agentClient.DeleteAutomationRule(rpcCtx, &pbAgent.DeleteAutomationRuleRequest{RuleId: ruleID})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		jsonResponse(w, http.StatusOK, map[string]string{"status": "deleted"})

	default:
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
	}
}

// handleAutomationSuggestions proxies automation suggestion endpoints to Agent gRPC.
// Routes: GET /api/automation/suggestions
//
//	POST /api/automation/suggestions/{id}/approve
//	POST /api/automation/suggestions/{id}/reject
func (s *GatewayServer) handleAutomationSuggestions(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	parts := strings.Split(strings.TrimSuffix(r.URL.Path, "/"), "/")
	var suggestionID, action string
	if len(parts) >= 5 && parts[4] != "" {
		suggestionID = parts[4]
	}
	if len(parts) >= 6 && parts[5] != "" {
		action = parts[5]
	}

	switch {
	case r.Method == http.MethodGet && suggestionID == "":
		if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
			return
		}
		rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		resp, err := s.agentClient.GetPendingSuggestions(rpcCtx, &pbAgent.GetPendingSuggestionsRequest{})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		jsonResponse(w, http.StatusOK, resp.Suggestions)

	case r.Method == http.MethodPost && suggestionID != "" && action == "approve":
		if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
			return
		}
		rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		resp, err := s.agentClient.ApproveSuggestion(rpcCtx, &pbAgent.ApproveSuggestionRequest{SuggestionId: suggestionID})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		jsonResponse(w, http.StatusOK, map[string]any{"ok": resp.Ok, "rule_id": resp.RuleId})

	case r.Method == http.MethodPost && suggestionID != "" && action == "reject":
		if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
			return
		}
		rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		_, err := s.agentClient.RejectSuggestion(rpcCtx, &pbAgent.RejectSuggestionRequest{SuggestionId: suggestionID})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		jsonResponse(w, http.StatusOK, map[string]string{"status": "rejected"})

	default:
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
	}
}

type responseWriter struct {
	http.ResponseWriter
	statusCode int
}

func (rw *responseWriter) WriteHeader(code int) {
	rw.statusCode = code
	rw.ResponseWriter.WriteHeader(code)
}

func (rw *responseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := rw.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, fmt.Errorf("response writer does not implement http.Hijacker")
	}
	return hijacker.Hijack()
}
