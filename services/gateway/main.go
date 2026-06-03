package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/types/known/structpb"

	pbAgent "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/agent"
	pbEvents "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/events"
	pbMatter "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/matter"
	pbTypes "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/types"
	"github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/shared-go/logger"
	"google.golang.org/protobuf/proto"
)

var log = logger.New("gateway")

var upgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool {
		return true // Allow all origins for local development
	},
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
	Type      string                 `json:"type"`       // "chat" | "control"
	Message   string                 `json:"message"`
	SessionID string                 `json:"session_id"`
	NodeID    string                 `json:"node_id"`
	EP        int32                  `json:"ep"`
	CL        int32                  `json:"cl"`
	Command   string                 `json:"command"`
	Value     map[string]interface{} `json:"value"`
}

// wsHub tracks all active WebSocket connections for broadcasting device state events.
var (
	wsClients   = make(map[*SafeWebSocket]struct{})
	wsClientsMu sync.Mutex
)

func registerWSClient(ws *SafeWebSocket) {
	wsClientsMu.Lock()
	wsClients[ws] = struct{}{}
	wsClientsMu.Unlock()
}

func unregisterWSClient(ws *SafeWebSocket) {
	wsClientsMu.Lock()
	delete(wsClients, ws)
	wsClientsMu.Unlock()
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
	return nil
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
	ReqID string `json:"req_id,omitempty"`
	Token string `json:"token,omitempty"`
	Done  bool   `json:"done,omitempty"`
	Error string `json:"error,omitempty"`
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
	db           *sql.DB
	agentClient  pbAgent.AgentServiceClient
	matterClient pbMatter.MatterServiceClient
	spacesCache  responseCache
	devicesCache responseCache
	s2sClient    *AuthS2SClient
}

func main() {
	// 1. Initialize configuration with intelligent fallbacks (config.go)
	LoadConfig()

	// 2. Initialize SQLite Database and apply migrations (db.go)
	db, err := InitDatabase()
	if err != nil {
		log.Error("CRITICAL: Failed to initialize database", "err", err)
		os.Exit(1)
	}
	defer db.Close()

	// 3. Initialize Control Network Redis UDS Connection (redis.go)
	rdb, err := InitRedis()
	if err != nil {
		log.Error("CRITICAL: Failed to initialize Redis", "err", err)
		os.Exit(1)
	}
	defer rdb.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// 4. Dial Agent Service over UDS with robust connection retry policy (D8 / grpcRetryConfig)
	log.Info("Connecting to Agent Service over UDS", "socket", GlobalConfig.AgentSocket)
	agentConn, err := grpc.NewClient(
		fmt.Sprintf("unix://%s", GlobalConfig.AgentSocket),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultServiceConfig(grpcRetryConfig),
	)
	if err != nil {
		log.Error("CRITICAL: Failed to dial Agent Service", "err", err)
		os.Exit(1)
	}
	defer agentConn.Close()
	agentClient := pbAgent.NewAgentServiceClient(agentConn)

	// 5. Dial Matter Service over UDS with robust connection retry policy (D8 / grpcRetryConfig)
	log.Info("Connecting to Matter Service over UDS", "socket", GlobalConfig.MatterSocket)
	matterConn, err := grpc.NewClient(
		fmt.Sprintf("unix://%s", GlobalConfig.MatterSocket),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultServiceConfig(grpcRetryConfig),
	)
	if err != nil {
		// Log warning but continue, as Matter might be commissioned later or start asynchronously
		log.Warn("Could not establish immediate dial to Matter Service UDS", "err", err)
	}
	defer matterConn.Close()
	matterClient := pbMatter.NewMatterServiceClient(matterConn)

	// 6. Start UDS gRPC Server (grpc_server.go)
	grpcServer, err := StartGRPCServer(ctx, db)
	if err != nil {
		log.Error("CRITICAL: Failed to start gRPC Server", "err", err)
		os.Exit(1)
	}
	_ = grpcServer // kept in life span via context management inside StartGRPCServer

	authServerURL := os.Getenv("AUTH_SERVER_URL")
	if authServerURL == "" {
		authServerURL = "http://localhost:3000"
	}
	s2sClientID := os.Getenv("S2S_CLIENT_ID")
	if s2sClientID == "" {
		s2sClientID = "test-client-cc"
	}
	s2sClientSecret := os.Getenv("S2S_CLIENT_SECRET")
	if s2sClientSecret == "" {
		s2sClientSecret = "test-secret-cc"
	}
	s2sClient := NewAuthS2SClient(authServerURL, s2sClientID, s2sClientSecret)


	if !GlobalConfig.MockAuth {
		log.Info("Bootstrapping user profiles from auth-server")
		if err := s2sClient.BootstrapProfiles(ctx); err != nil {
			log.Warn("Failed to bootstrap user profiles from auth-server", "err", err)
		}
	}


	server := &GatewayServer{
		db:           db,
		agentClient:  agentClient,
		matterClient: matterClient,
		s2sClient:    s2sClient,
	}

	// 7. Register REST / WS API Handlers
	cors := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Access-Control-Allow-Origin", "*")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type,X-Request-Id,X-Correlation-Id")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			h(w, r)
		}
	}

	loggingMiddleware := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			reqID := r.Header.Get("X-Request-Id")
			corrID := r.Header.Get("X-Correlation-Id")
			userID := r.Header.Get("X-User-Id")
			if userID == "" {
				userID = "anonymous"
			}
			rw := &responseWriter{ResponseWriter: w, statusCode: http.StatusOK}
			h(rw, r)
			duration := time.Since(start)
			reqLog := logger.WithTrace(log, reqID, corrID)
			reqLog.Info("REST API Request Processed",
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
	http.HandleFunc("/api/devices", loggingMiddleware(cors(server.handleDevices)))
	http.HandleFunc("/api/devices/", loggingMiddleware(cors(server.handleDevices)))
	http.HandleFunc("/api/devices/commission", loggingMiddleware(cors(server.handleCommission)))
	http.HandleFunc("/api/auth/revoke/", loggingMiddleware(cors(server.handleAuthRevoke)))
	http.HandleFunc("/api/auth/ott", loggingMiddleware(cors(server.handleAuthOTT)))
	http.HandleFunc("/api/automation/rules", loggingMiddleware(cors(server.handleAutomationRules)))
	http.HandleFunc("/api/automation/rules/", loggingMiddleware(cors(server.handleAutomationRules)))
	http.HandleFunc("/api/automation/suggestions", loggingMiddleware(cors(server.handleAutomationSuggestions)))
	http.HandleFunc("/api/automation/suggestions/", loggingMiddleware(cors(server.handleAutomationSuggestions)))
	http.HandleFunc("/health", loggingMiddleware(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("OK"))
	}))
	http.HandleFunc("/debug", loggingMiddleware(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, "./debug.html")
	}))

	// 8. Subscribe to Matter attribute_changed events and broadcast to all WS clients
	go func() {
		sub := GlobalRedis.client.Subscribe(ctx, "omnihub:event:matter:attribute_changed")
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
	ID    string
	Name  string
	Role  string // "SYSTEM_ADMIN" | "member"
	Email string
}

// authenticate extracts and verifies authorization tokens/headers injected by Tyk Gateway (auth.md)
func (s *GatewayServer) authenticate(r *http.Request) (*UserSession, error) {
	if GlobalConfig.MockAuth {
		return &UserSession{
			ID:    "user-mock-001",
			Name:  "Mock 아빠",
			Role:  "SYSTEM_ADMIN",
			Email: "system_admin@omnihub.local",
		}, nil
	}

	userID := r.Header.Get("X-User-Id")
	userRole := r.Header.Get("X-User-Role")
	userEmail := r.Header.Get("X-User-Email")
	userName := r.Header.Get("X-User-Name") // Optional name if resolved by Tyk

	// 1. If Tyk-injected identity headers are present, trust them (Production path)
	if userID != "" && userRole != "" {
		return &UserSession{
			ID:    userID,
			Name:  userName,
			Role:  userRole,
			Email: userEmail,
		}, nil
	}

	// 2. If Tyk headers are missing, check "Authorization: Bearer <token>" header (Local debug/sandbox path)
	authHeader := r.Header.Get("Authorization")
	if len(authHeader) > 7 && authHeader[:7] == "Bearer " {
		token := authHeader[7:]
		session, err := s.verifyUserToken(r.Context(), token)
		if err == nil {
			log.Info("Successfully authenticated user token via auth-server backchannel", "userID", session.ID, "role", session.Role)
			return session, nil
		}
		log.Warn("Failed to verify user token via auth-server", "err", err)
	}

	return nil, fmt.Errorf("unauthorized: missing Tyk-injected identity headers or invalid Bearer token")
}

// verifyUserToken calls auth-server's /api/auth/me backend using user's Bearer token
func (s *GatewayServer) verifyUserToken(ctx context.Context, token string) (*UserSession, error) {
	authServerURL := os.Getenv("AUTH_SERVER_URL")
	if authServerURL == "" {
		authServerURL = "http://localhost:8080" // fallback
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, authServerURL+"/api/auth/me", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")

	// Relay trace IDs if present
	if reqID, ok := ctx.Value("x-request-id").(string); ok && reqID != "" {
		req.Header.Set("X-Request-Id", reqID)
		corrID, _ := ctx.Value("x-correlation-id").(string)
		if corrID == "" {
			corrID = reqID
		}
		req.Header.Set("X-Correlation-Id", corrID)
	}

	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("auth-server returned status %d: %s", resp.StatusCode, string(body))
	}

	var res struct {
		ID    string `json:"id"`
		Name  string `json:"name"`
		Role  string `json:"role"`
		Email string `json:"email"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return nil, err
	}

	return &UserSession{
		ID:    res.ID,
		Name:  res.Name,
		Role:  res.Role,
		Email: res.Email,
	}, nil
}

// authorize verifies if the user meets the minimal role requirement
func (s *GatewayServer) authorize(w http.ResponseWriter, r *http.Request, minimumRole string) (*UserSession, bool) {
	session, err := s.authenticate(r)
	if err != nil {
		log.Error("Authentication failed", "err", err)
		http.Error(w, "401 Unauthorized: Identity validation failed", http.StatusUnauthorized)
		return nil, false
	}

	// SYSTEM_ADMIN role has absolute clearance
	if session.Role == "SYSTEM_ADMIN" {
		return session, true
	}

	// If member requested and user is member, allow
	if minimumRole == "member" && session.Role == "member" {
		return session, true
	}

	log.Warn("Authorization denied: role mismatch", "user", session.ID, "role", session.Role, "required", minimumRole)
	http.Error(w, "403 Forbidden: Insufficient administrative privileges", http.StatusForbidden)
	return nil, false
}

// jsonResponse helper to respond with JSON structured payloods
func jsonResponse(w http.ResponseWriter, statusCode int, data interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(statusCode)
	_ = json.NewEncoder(w).Encode(data)
}

// -----------------------------------------------------------------------------
// REST API Handlers
// -----------------------------------------------------------------------------

// handleSpaces processes CRUD requests for home spaces (spaces)
func (s *GatewayServer) handleSpaces(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	switch r.Method {
	case http.MethodGet:
		// member+ clearance
		if _, ok := s.authorize(w, r, "member"); !ok {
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
		// SYSTEM_ADMIN only clearance
		if _, ok := s.authorize(w, r, "SYSTEM_ADMIN"); !ok {
			return
		}

		var body struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.ID == "" || body.Name == "" {
			http.Error(w, "Bad Request: id and name are required", http.StatusBadRequest)
			return
		}

		err := CreateSpaceTx(ctx, s.db, body.ID, body.Name)
		if err != nil {
			log.Error("CreateSpaceTx failed", "err", err)
			http.Error(w, "Transaction failed: "+err.Error(), http.StatusInternalServerError)
			return
		}
		s.spacesCache.invalidate()

		jsonResponse(w, http.StatusCreated, map[string]string{"status": "space created", "id": body.ID})

	case http.MethodPut:
		// SYSTEM_ADMIN only clearance
		if _, ok := s.authorize(w, r, "SYSTEM_ADMIN"); !ok {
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
		if err != nil {
			log.Error("UpdateSpaceTx failed", "space_id", spaceID, "err", err)
			http.Error(w, "Transaction failed: "+err.Error(), http.StatusInternalServerError)
			return
		}
		s.spacesCache.invalidate()

		jsonResponse(w, http.StatusOK, map[string]string{"status": "space updated"})

	case http.MethodDelete:
		// SYSTEM_ADMIN only clearance
		if _, ok := s.authorize(w, r, "SYSTEM_ADMIN"); !ok {
			return
		}

		parts := strings.Split(r.URL.Path, "/")
		if len(parts) < 4 || parts[3] == "" {
			http.Error(w, "Bad Request: space_id path variable is required", http.StatusBadRequest)
			return
		}
		spaceID := parts[3]

		err := DeleteSpaceTx(ctx, s.db, spaceID)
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

// handleDevices retrieves unified list (Assigned SQLite + Unassigned Redis) and performs allocations
func (s *GatewayServer) handleDevices(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	switch r.Method {
	case http.MethodGet:
		// member+ clearance
		if _, ok := s.authorize(w, r, "member"); !ok {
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

		// 2. Fetch unassigned devices cached in 제어망 Redis (omnihub:unassigned_devices)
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
		// SYSTEM_ADMIN only clearance - Allocate space and name (Assign)
		// Expected path format: /api/devices/{node_id}/{ep}
		if _, ok := s.authorize(w, r, "SYSTEM_ADMIN"); !ok {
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

		var body struct {
			Label   string `json:"label"`
			SpaceID string `json:"space_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Label == "" || body.SpaceID == "" {
			http.Error(w, "Bad Request: label and space_id are required", http.StatusBadRequest)
			return
		}

		err := AssignDeviceTx(ctx, s.db, nodeID, ep, body.Label, body.SpaceID)
		if err != nil {
			log.Error("AssignDeviceTx failed", "node_id", nodeID, "ep", ep, "err", err)
			http.Error(w, "Transaction failed: "+err.Error(), http.StatusInternalServerError)
			return
		}
		s.devicesCache.invalidate()

		jsonResponse(w, http.StatusOK, map[string]string{"status": "device assigned successfully"})

	case http.MethodDelete:
		// owner only clearance - Delete 기기
		// Expected path format: /api/devices/{node_id}
		if _, ok := s.authorize(w, r, "owner"); !ok {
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

	// SYSTEM_ADMIN only clearance
	if _, ok := s.authorize(w, r, "SYSTEM_ADMIN"); !ok {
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
		log.Error("MatterService.Commission gRPC call failed", "err", err)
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

// handleAuthRevoke invokes auth-core S2S API to enforce emergency session revoking (D9 Session Killswitch)
func (s *GatewayServer) handleAuthRevoke(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}

	// SYSTEM_ADMIN only clearance
	if _, ok := s.authorize(w, r, "SYSTEM_ADMIN"); !ok {
		return
	}

	parts := strings.Split(r.URL.Path, "/")
	if len(parts) < 5 || parts[4] == "" {
		http.Error(w, "Bad Request: user_id path parameter is required", http.StatusBadRequest)
		return
	}
	targetUserID := parts[4]

	log.Info("Emergency Revoke initiated by SYSTEM_ADMIN", "target_user", targetUserID)

	if s.s2sClient == nil {
		http.Error(w, "S2S Client not initialized", http.StatusInternalServerError)
		return
	}

	// Call RevokeUserSessions (Client Credentials Flow & Trace ID Relay automatically applied)
	err := s.s2sClient.RevokeUserSessions(r.Context(), targetUserID)
	if err != nil {
		log.Error("S2S Revoke API call failed", "target_user", targetUserID, "err", err)
		http.Error(w, "S2S Backchannel Auth Call failed: "+err.Error(), http.StatusInternalServerError)
		return
	}

	log.Info("Successfully revoked all active tokens and sessions", "target_user", targetUserID)
	jsonResponse(w, http.StatusOK, map[string]string{"status": "session revoked", "user_id": targetUserID})
}

// handleAuthOTT requests a One-Time Token (OTT) from auth-core for secure messenger bot pairing (auth.md §2.2)
func (s *GatewayServer) handleAuthOTT(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}

	// member+ clearance
	_, ok := s.authorize(w, r, "member")
	if !ok {
		return
	}

	// Extract authorization bearer token to relay user context to auth-server
	authHeader := r.Header.Get("Authorization")
	if authHeader == "" {
		http.Error(w, "Unauthorized: Missing Authorization Bearer Token", http.StatusUnauthorized)
		return
	}

	// Parse custom request body for OTT configuration (fallback to defaults if missing)
	var body struct {
		Scope      string `json:"scope"`
		TokenType  string `json:"tokenType"`
		TTLSeconds int    `json:"ttlSeconds"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)

	if body.Scope == "" {
		body.Scope = "device_pairing" // Default to pairing scope
	}
	if body.TokenType == "" {
		body.TokenType = "UUID"
	}
	if body.TTLSeconds <= 0 {
		if body.Scope == "websocket_handshake" {
			body.TTLSeconds = 60
		} else {
			body.TTLSeconds = 300
		}
	}

	log.Info("Generating OTT Token via S2S Relay", "scope", body.Scope)

	authServerURL := os.Getenv("AUTH_SERVER_URL")
	if authServerURL == "" {
		authServerURL = "http://localhost:3000"
	}

	reqBody, _ := json.Marshal(map[string]any{
		"scope":      body.Scope,
		"tokenType":  body.TokenType,
		"ttlSeconds": body.TTLSeconds,
	})

	apiReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, authServerURL+"/api/auth/ott/issue", bytes.NewBuffer(reqBody))
	if err != nil {
		http.Error(w, "Failed to initialize S2S request: "+err.Error(), http.StatusInternalServerError)
		return
	}

	apiReq.Header.Set("Content-Type", "application/json")
	apiReq.Header.Set("Authorization", authHeader) // Relay user JWT token

	// Propagate trace headers
	requestID := r.Header.Get("X-Request-Id")
	correlationID := r.Header.Get("X-Correlation-Id")
	if requestID != "" {
		apiReq.Header.Set("X-Request-Id", requestID)
		if correlationID == "" {
			correlationID = requestID
		}
		apiReq.Header.Set("X-Correlation-Id", correlationID)
	}

	client := &http.Client{Timeout: 5 * time.Second}
	apiResp, err := client.Do(apiReq)
	if err != nil {
		log.Error("S2S OTT Issue API call failed", "err", err)
		http.Error(w, "S2S Backchannel OTT Call failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer apiResp.Body.Close()

	if apiResp.StatusCode != http.StatusCreated && apiResp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(apiResp.Body)
		log.Error("S2S OTT Issue API returned non-OK status", "status", apiResp.StatusCode, "body", string(bodyBytes))
		http.Error(w, fmt.Sprintf("Auth core rejected OTT Issue: Status %d", apiResp.StatusCode), http.StatusInternalServerError)
		return
	}

	var authCoreResponse struct {
		Token     string `json:"token"`
		ExpiresAt string `json:"expiresAt"`
	}
	if err := json.NewDecoder(apiResp.Body).Decode(&authCoreResponse); err != nil {
		http.Error(w, "Failed to decode auth-core OTT response", http.StatusInternalServerError)
		return
	}

	jsonResponse(w, http.StatusOK, map[string]interface{}{
		"ott":        authCoreResponse.Token,
		"expires_at": authCoreResponse.ExpiresAt,
		"details":    "One-Time Token created successfully.",
	})
}

// -----------------------------------------------------------------------------
// SafeWebSocket wraps a websocket.Conn with a sync.Mutex to guarantee thread-safe writes.
// This prevents concurrent write panic crashes when multiple goroutines write to the same WebSocket.
type SafeWebSocket struct {
	ws *websocket.Conn
	mu sync.Mutex
}

func NewSafeWebSocket(ws *websocket.Conn) *SafeWebSocket {
	return &SafeWebSocket{ws: ws}
}

func (sw *SafeWebSocket) WriteMessage(messageType int, data []byte) error {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	return sw.ws.WriteMessage(messageType, data)
}

func (sw *SafeWebSocket) Close() error {
	return sw.ws.Close()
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

	var userID string
	var userName string
	var userRole string

	if GlobalConfig.MockAuth {
		userID = "user-mock-001"
		userName = "Mock 아빠"
		userRole = "SYSTEM_ADMIN"
	} else {
		// Secure WebSocket Handshake: Validate query parameter JWT token (D9 WebSocket Token verify)
		token := r.URL.Query().Get("token")
		if token != "" {
			session, err := s.verifyUserToken(r.Context(), token)
			if err != nil {
				log.Warn("WebSocket token verification failed", "err", err)
				http.Error(w, "Forbidden: Invalid or expired WebSocket token", http.StatusForbidden)
				return
			}
			userID = session.ID
			userRole = session.Role
			userName = session.Name
			if userName == "" {
				userName = "User (" + session.ID + ")"
			}

			// Proactively trigger profile caching for this user (ETag optimization automatically handles redundant S2S)
			go func() {
				if s.s2sClient != nil {
					_, _ = s.s2sClient.GetUserProfile(context.Background(), session.ID)
				}
			}()
		} else {
			// Fallback: extract credentials from Tyk-injected headers if no token is supplied
			userID = r.Header.Get("X-User-Id")
			userName = r.Header.Get("X-User-Name")
			userRole = r.Header.Get("X-User-Role")
			if userID == "" {
				http.Error(w, "Unauthorized: no token or identity headers provided", http.StatusUnauthorized)
				return
			}
		}
	}

	wsConn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Error("WebSocket upgrade failed", "err", err)
		return
	}

	ws := NewSafeWebSocket(wsConn)
	registerWSClient(ws)
	defer func() {
		unregisterWSClient(ws)
		ws.Close()
	}()

	// Extract trace IDs from Tyk-injected headers (present only at upgrade handshake)
	requestID := r.Header.Get("X-Request-Id")
	correlationID := r.Header.Get("X-Correlation-Id")
	if requestID == "" {
		requestID = "req-local-" + uuid.NewString()[:18]
	}
	if correlationID == "" {
		correlationID = requestID
	}
	connLog := logger.WithTrace(log, requestID, correlationID)
	connLog.Info("WebSocket client connected", "addr", ws.RemoteAddr().String(), "user_id", userID)

	user := &pbTypes.User{
		Id:   userID,
		Name: userName,
		Role: userRole,
	}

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

		if req.SessionID == "" {
			req.SessionID = "sess-default-ws"
		}

		connLog.Info("WebSocket message received", "session_id", req.SessionID, "type", req.Type, "message", req.Message)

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
				"x-request-id", requestID,
				"x-correlation-id", correlationID,
			)
			ctrlCtx = metadata.NewOutgoingContext(ctrlCtx, md)
			resp, err := s.matterClient.InvokeCommand(ctrlCtx, ctrlReq)
			ctrlCancel()
			var result map[string]interface{}
			if err != nil {
				connLog.Error("Matter InvokeCommand failed", "err", err)
				result = map[string]interface{}{"ok": false, "error": err.Error()}
			} else {
				result = map[string]interface{}{"ok": resp.Ok, "error": resp.Error}
			}
			b, _ := json.Marshal(result)
			_ = ws.WriteMessage(websocket.TextMessage, b)
			continue
		}

		// 1. Concurrency control: Safely cancel previous streaming call to prevent memory leak and token overlaps
		if cancelPrevStream != nil {
			connLog.Info("Cancelling previous active LLM stream to prevent concurrency collision and resource leaks", "session_id", req.SessionID)
			cancelPrevStream()
		}

		// 2. Spawn 60 seconds strict LLM Chat Streaming RPC timeout (D8)
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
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
					connLog.Info("gRPC Chat stream canceled externally or timed out")
					return
				default:
					resp, err := stream.Recv()
					if err == io.EOF {
						connLog.Info("gRPC stream completed")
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
					wsResp.ReqID = resp.ReqId

					switch p := resp.Payload.(type) {
					case *pbAgent.ChatStreamResponse_Token:
						wsResp.Token = p.Token
					case *pbAgent.ChatStreamResponse_Done:
						wsResp.Done = p.Done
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

// handleSync scans all device state keys in Redis and sends the current snapshot to a single client.
// Key format: omnihub:device:{node_id}:{ep}:state  Field format: cl:{cl}:{attribute}
func (s *GatewayServer) handleSync(ws *SafeWebSocket) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var cursor uint64
	for {
		keys, nextCursor, err := GlobalRedis.client.Scan(ctx, cursor, "omnihub:device:*:state", 100).Result()
		if err != nil {
			log.Warn("Redis SCAN failed during sync", "err", err)
			return
		}
		for _, key := range keys {
			// omnihub:device:{node_id}:{ep}:state
			parts := strings.SplitN(key, ":", 5)
			if len(parts) != 5 {
				continue
			}
			nodeID := parts[2]
			var ep int32
			if _, err := fmt.Sscanf(parts[3], "%d", &ep); err != nil {
				continue
			}
			fields, err := GlobalRedis.client.HGetAll(ctx, key).Result()
			if err != nil {
				continue
			}
			for field, raw := range fields {
				// cl:{cl}:{attribute}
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
		cursor = nextCursor
		if cursor == 0 {
			break
		}
	}
}

func (s *GatewayServer) sendWSError(ws *SafeWebSocket, code, details string) {
	errResp := WSResponse{
		Error: fmt.Sprintf("[%s] %s", code, details),
	}
	bytes, _ := json.Marshal(errResp)
	_ = ws.WriteMessage(websocket.TextMessage, bytes)
}

// handleAutomationRules proxies CRUD for automation rules to Agent gRPC.
// Routes: GET/POST /api/automation/rules, PATCH/DELETE /api/automation/rules/{id}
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
		if _, ok := s.authorize(w, r, "member"); !ok {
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
		if _, ok := s.authorize(w, r, "SYSTEM_ADMIN"); !ok {
			return
		}
		var body struct {
			Name          string `json:"name"`
			TriggerEvents string `json:"trigger_events"`
			Action        string `json:"action"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Name == "" || body.Action == "" {
			http.Error(w, "Bad Request: name and action are required", http.StatusBadRequest)
			return
		}
		rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		rule, err := s.agentClient.CreateAutomationRule(rpcCtx, &pbAgent.CreateAutomationRuleRequest{
			Name: body.Name, TriggerEvents: body.TriggerEvents, Action: body.Action,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		jsonResponse(w, http.StatusCreated, rule)

	case http.MethodPatch:
		if _, ok := s.authorize(w, r, "SYSTEM_ADMIN"); !ok {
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
			RuleId: ruleID, Enabled: body.Enabled,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		jsonResponse(w, http.StatusOK, rule)

	case http.MethodDelete:
		if _, ok := s.authorize(w, r, "SYSTEM_ADMIN"); !ok {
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
		if _, ok := s.authorize(w, r, "member"); !ok {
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
		if _, ok := s.authorize(w, r, "SYSTEM_ADMIN"); !ok {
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
		if _, ok := s.authorize(w, r, "SYSTEM_ADMIN"); !ok {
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
