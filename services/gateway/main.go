package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	pbAgent "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/agent"
	pbEvents "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/events"
	pbMatter "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/matter"
	pbSupervisor "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/supervisor"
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

// wsHub tracks all active WebSocket connections — broadcast set + per-user index
// (per-user는 N6 ws_active refcount + 알림 토스트 타깃 push에 사용).
var (
	wsClients   = make(map[*SafeWebSocket]struct{})
	wsUserConns = make(map[string]map[*SafeWebSocket]struct{}) // user_id → conns
	wsClientsMu sync.Mutex
)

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
	http.HandleFunc("/api/chat/sessions", loggingMiddleware(cors(server.handleChatSessions))) // GET 본인 세션 목록(Agent ListChatSessions 프록시, D29)
	http.HandleFunc("/api/chat/history", loggingMiddleware(cors(server.handleChatHistory)))   // GET ?session_id= 본인 세션 이력(Agent GetChatHistory 프록시, D29)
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

// -----------------------------------------------------------------------------
// REST API Handlers
// -----------------------------------------------------------------------------

// -----------------------------------------------------------------------------
// SafeWebSocket serializes ALL writes through a single writer goroutine (writePump):
// 모든 producer(broadcast·toast·chat 스트림·sync)는 버퍼 send 채널로 enqueue만 하고,
// 오직 writePump만 conn.WriteMessage를 호출한다(단일 writer, svc-gateway.md §165-173).
// 느린 클라이언트로 버퍼가 차면 해당 연결만 종료해 producer를 블로킹하지 않는다(backpressure §172).
var errWSClosed = errors.New("websocket connection closing")
