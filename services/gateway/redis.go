package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
	"google.golang.org/protobuf/proto"

	pbGateway "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/gateway"
)

// reconnect 콜백 — Redis client가 (재)연결될 때마다 호출(X2, redis-keys §11.6).
// Redis 재시작→연결 끊김+재연결→OnConnect 발화→그 서비스가 자기 sync 역할 재실행.
var (
	reconnectCB func()
	reconnectMu sync.Mutex
)

// SetReconnectCallback registers the re-mirror callback invoked on each Redis (re)connect.
func SetReconnectCallback(cb func()) {
	reconnectMu.Lock()
	reconnectCB = cb
	reconnectMu.Unlock()
}

func fireReconnect() {
	reconnectMu.Lock()
	cb := reconnectCB
	reconnectMu.Unlock()
	if cb != nil {
		go cb() // OnConnect 동기 실행 중 Redis I/O 금지 → 별도 goroutine
	}
}

// Redis keys — 정본: design/redis-keys.md (단일 출처)
const (
	RedisKeySpaces           = "omnihub:state:home:spaces"       // §2 Hash {space_id→name}
	RedisKeyDeviceRegs       = "omnihub:state:device:reg"        // §3 Hash {node:ep→{label,space_id}}
	RedisKeyUnassignedDevice = "omnihub:state:device:unassigned" // §3 Hash {node→catalog} (Matter 소유)

	RedisChannelProfileUpdated = "omnihub:event:home:profile_updated" // redis-keys §2 → Agent self-heal

	// 평면도 live-bound(frontend.md §13-6): floorplan/placement 재오서링을 대시보드(월패드·웹)에
	// 실시간 전파. signal-only(geometry 본문 미포함) — 수신 클라가 GET /api/floorplan 으로 refetch.
	RedisChannelFloorplanChanged = "omnihub:event:home:floorplan_changed"

	// 자동화 규칙 변경 → 여러 화면 실시간 동기화(frontend.md §11-2). agent 가 모든 룰 변경
	// (Create/Update/Toggle/Delete + chat 도구·시드)에서 발행. signal-only(평문 "rules_updated") —
	// 수신 클라가 GET /api/automation/rules 로 refetch.
	RedisChannelAutomationRulesUpdated = "omnihub:event:automation:rules_updated"

	// 기기 레지스트리 변경(공간배정·라벨·신규등록) → 대시보드(월패드·웹) 실시간 동기화(frontend.md §13-6).
	// signal-only(고정 JSON) — 수신 클라가 GET /api/devices 로 refetch(grid 재그룹·핀 라벨·신규 핀).
	RedisChannelDeviceRegistryChanged = "omnihub:event:home:device_registry_changed"
)

type RedisService struct {
	client *redis.Client
}

var GlobalRedis *RedisService

// InitRedis initializes the Control Network Redis Client using Unix Domain Socket (UDS)
// It performs exponential backoff retries for up to 30 seconds to survive transient start issues.
func InitRedis() (*RedisService, error) {
	var rdb *redis.Client
	if _, err := os.Stat(GlobalConfig.RedisSocket); err == nil {
		log.Info("Initializing Control Network Redis client (UDS)", "socket", GlobalConfig.RedisSocket)
		rdb = redis.NewClient(&redis.Options{
			Network: "unix",
			Addr:    GlobalConfig.RedisSocket,
			OnConnect: func(_ context.Context, _ *redis.Conn) error {
				fireReconnect()
				return nil
			},
		})
	} else {
		addr := os.Getenv("REDIS_ADDR")
		if addr == "" {
			addr = "127.0.0.1:6379"
		}
		log.Warn("Control Network Redis UDS socket not found, falling back to TCP", "socket", GlobalConfig.RedisSocket, "addr", addr)
		rdb = redis.NewClient(&redis.Options{
			Addr: addr,
			OnConnect: func(_ context.Context, _ *redis.Conn) error {
				fireReconnect()
				return nil
			},
		})
	}

	// Perform exponential backoff connection verification (D8)
	ctx := context.Background()
	maxRetryDuration := 30 * time.Second
	startTime := time.Now()
	attempt := 0

	for {
		err := rdb.Ping(ctx).Err()
		if err == nil {
			log.Info("Successfully connected to Control Network Redis (UDS)")
			break
		}

		attempt++
		elapsed := time.Since(startTime)
		if elapsed >= maxRetryDuration {
			rdb.Close()
			return nil, fmt.Errorf("failed to connect to Redis after 30 seconds (attempts: %d): %w", attempt, err)
		}

		// Calculate backoff: min 100ms, max 2s, exponential multiplier 2.0
		backoff := time.Duration(math.Min(float64(2000*time.Millisecond), float64(100*time.Millisecond)*math.Pow(2, float64(attempt-1))))

		log.Warn("Failed to ping Redis, retrying...",
			"attempt", attempt,
			"backoff", backoff,
			"elapsed", elapsed,
			"err", err,
		)

		time.Sleep(backoff)
	}

	GlobalRedis = &RedisService{client: rdb}
	return GlobalRedis, nil
}

// Close closes the Redis connection
func (r *RedisService) Close() error {
	if r == nil || r.client == nil {
		return nil
	}
	log.Info("Closing Redis connection")
	return r.client.Close()
}

// HSetSpace mirrors space registration to Redis
func (r *RedisService) HSetSpace(ctx context.Context, spaceID, spaceName string) error {
	if r == nil || r.client == nil {
		return fmt.Errorf("control network Redis client is not initialized or offline")
	}
	log.Info("HSET Redis spaces mirror", "space_id", spaceID, "name", spaceName, "event", "space.mirrored")
	return r.client.HSet(ctx, RedisKeySpaces, spaceID, spaceName).Err()
}

// HDelSpace removes space registration from Redis mirror
func (r *RedisService) HDelSpace(ctx context.Context, spaceID string) error {
	if r == nil || r.client == nil {
		return fmt.Errorf("control network Redis client is not initialized or offline")
	}
	log.Info("HDEL Redis spaces mirror", "space_id", spaceID, "event", "space.unmirrored")
	return r.client.HDel(ctx, RedisKeySpaces, spaceID).Err()
}

// DeviceRegistrationJSON represents the value format mapped in state:device:reg
type DeviceRegistrationJSON struct {
	Label      string `json:"label"`
	SpaceID    string `json:"space_id"`
	DeviceType int32  `json:"device_type"` // Matter Device Type ID 스냅샷(D25 §25.3) — canon(en/ko) 조회 키. cluster_id 아님.
}

// HSetDeviceReg mirrors device registration metadata to Redis
func (r *RedisService) HSetDeviceReg(ctx context.Context, nodeID string, ep int32, label, spaceID string, deviceType int32) error {
	if r == nil || r.client == nil {
		return fmt.Errorf("control network Redis client is not initialized or offline")
	}
	regKey := fmt.Sprintf("%s:%d", nodeID, ep)
	data := DeviceRegistrationJSON{
		Label:      label,
		SpaceID:    spaceID,
		DeviceType: deviceType,
	}

	val, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("failed to marshal device registration: %w", err)
	}

	log.Info("HSET Redis device_regs mirror", "key", regKey, "val", string(val), "event", "device.mirrored")
	return r.client.HSet(ctx, RedisKeyDeviceRegs, regKey, val).Err()
}

// unassignedCatalog is a partial view of the Matter-owned state:device:unassigned JSON
// (services/matter/index.js buildCatalog) — only the fields needed for the device_type snapshot.
type unassignedCatalog struct {
	Endpoints []struct {
		Ep         int32 `json:"ep"`
		DeviceType int32 `json:"device_type"`
	} `json:"endpoints"`
}

// parseDeviceTypeFromCatalog extracts the Matter Device Type ID for ep from a raw unassigned
// catalog JSON (services/matter/index.js buildCatalog 형태). ep 부재 시 (0, nil) — canon-miss
// degrade. 순수 함수(Redis 무관)라 카탈로그 파싱 자체를 단위 검증 가능.
func parseDeviceTypeFromCatalog(raw string, ep int32) (int32, error) {
	var cat unassignedCatalog
	if err := json.Unmarshal([]byte(raw), &cat); err != nil {
		return 0, fmt.Errorf("failed to parse unassigned catalog: %w", err)
	}
	for _, e := range cat.Endpoints {
		if e.Ep == ep {
			return e.DeviceType, nil
		}
	}
	return 0, nil // ep not present → canon-miss degrade (0)
}

// GetUnassignedDeviceType reads the Matter Device Type ID for (nodeID, ep) from the
// unassigned catalog (Matter 소유) so AssignDevice can snapshot it into reg before the
// catalog entry is deleted (D25 §25.3). Returns (0, redis.Nil) when the node is no longer
// in the catalog (e.g. already assigned) — callers degrade gracefully (canon-miss).
func (r *RedisService) GetUnassignedDeviceType(ctx context.Context, nodeID string, ep int32) (int32, error) {
	if r == nil || r.client == nil {
		return 0, fmt.Errorf("control network Redis client is not initialized or offline")
	}
	raw, err := r.client.HGet(ctx, RedisKeyUnassignedDevice, nodeID).Result()
	if err != nil {
		return 0, err
	}
	return parseDeviceTypeFromCatalog(raw, ep)
}

// HDelDeviceReg removes device registration metadata from Redis mirror
func (r *RedisService) HDelDeviceReg(ctx context.Context, nodeID string, ep int32) error {
	if r == nil || r.client == nil {
		return fmt.Errorf("control network Redis client is not initialized or offline")
	}
	regKey := fmt.Sprintf("%s:%d", nodeID, ep)
	log.Info("HDEL Redis device_regs mirror", "key", regKey, "event", "device.unmirrored")
	return r.client.HDel(ctx, RedisKeyDeviceRegs, regKey).Err()
}

// HDelUnassignedDevice removes unassigned device entry from Redis mirror upon assignment
func (r *RedisService) HDelUnassignedDevice(ctx context.Context, nodeID string) error {
	if r == nil || r.client == nil {
		return fmt.Errorf("control network Redis client is not initialized or offline")
	}
	log.Info("HDEL Redis unassigned_devices", "node_id", nodeID)
	return r.client.HDel(ctx, RedisKeyUnassignedDevice, nodeID).Err()
}

// PublishProfileUpdated broadcasts HomeProfileResponse binary snapshot to all services
func (r *RedisService) PublishProfileUpdated(ctx context.Context, profile *pbGateway.HomeProfileResponse) error {
	if r == nil || r.client == nil {
		return fmt.Errorf("control network Redis client is not initialized or offline")
	}
	data, err := proto.Marshal(profile)
	if err != nil {
		return fmt.Errorf("failed to marshal HomeProfileResponse: %w", err)
	}

	log.Info("PUBLISH profile_updated event", "channel", RedisChannelProfileUpdated, "binary_size", len(data), "event", "profile.published")
	return r.client.Publish(ctx, RedisChannelProfileUpdated, data).Err()
}

// PublishFloorplanChanged 는 평면도 live-bound 신호(JSON 본문)를 발행한다(§13-6 Stage 1).
// 게이트웨이 WS 브리지(Stage 2)가 이 채널을 구독해 전 대시보드 클라이언트에 그대로 팬아웃한다.
func (r *RedisService) PublishFloorplanChanged(ctx context.Context, payload []byte) error {
	if r == nil || r.client == nil {
		return fmt.Errorf("control network Redis client is not initialized or offline")
	}
	return r.client.Publish(ctx, RedisChannelFloorplanChanged, payload).Err()
}

// PublishDeviceRegistryChanged 는 기기 레지스트리(공간배정·라벨·신규등록) 변경 신호를 발행한다(signal-only).
// 수신 클라가 /api/devices 를 refetch(grid 재그룹·핀 라벨·신규 핀).
func (r *RedisService) PublishDeviceRegistryChanged(ctx context.Context, payload []byte) error {
	if r == nil || r.client == nil {
		return fmt.Errorf("control network Redis client is not initialized or offline")
	}
	return r.client.Publish(ctx, RedisChannelDeviceRegistryChanged, payload).Err()
}
