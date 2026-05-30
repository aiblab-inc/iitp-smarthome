package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"time"

	"github.com/redis/go-redis/v9"
	"google.golang.org/protobuf/proto"

	pbEvents "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/events"
	pbGateway "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/gateway"
	pbTypes "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/types"
)

// Redis keys as defined in DESIGN.md & db-schema.md
const (
	RedisKeySpaces           = "omnihub:spaces"
	RedisKeyDeviceRegs       = "omnihub:device_regs"
	RedisKeyUnassignedDevice = "omnihub:unassigned_devices"

	RedisChannelProfileUpdated  = "omnihub:event:gateway:profile_updated"
	RedisChannelUserRoleUpdated = "omnihub:event:gateway:user_role_updated"
	RedisChannelUnassignedNew   = "omnihub:event:gateway:unassigned_new"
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
		})
	} else {
		log.Warn("Control Network Redis UDS socket not found, falling back to localhost TCP", "socket", GlobalConfig.RedisSocket)
		rdb = redis.NewClient(&redis.Options{
			Addr: "127.0.0.1:6379",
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
	log.Info("HSET Redis spaces mirror", "space_id", spaceID, "name", spaceName)
	return r.client.HSet(ctx, RedisKeySpaces, spaceID, spaceName).Err()
}

// HDelSpace removes space registration from Redis mirror
func (r *RedisService) HDelSpace(ctx context.Context, spaceID string) error {
	if r == nil || r.client == nil {
		return fmt.Errorf("control network Redis client is not initialized or offline")
	}
	log.Info("HDEL Redis spaces mirror", "space_id", spaceID)
	return r.client.HDel(ctx, RedisKeySpaces, spaceID).Err()
}

// DeviceRegistrationJSON represents the value format mapped in omnihub:device_regs
type DeviceRegistrationJSON struct {
	Label   string `json:"label"`
	SpaceID string `json:"space_id"`
}

// HSetDeviceReg mirrors device registration metadata to Redis
func (r *RedisService) HSetDeviceReg(ctx context.Context, nodeID string, ep int32, label, spaceID string) error {
	if r == nil || r.client == nil {
		return fmt.Errorf("control network Redis client is not initialized or offline")
	}
	regKey := fmt.Sprintf("%s:%d", nodeID, ep)
	data := DeviceRegistrationJSON{
		Label:   label,
		SpaceID: spaceID,
	}

	val, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("failed to marshal device registration: %w", err)
	}

	log.Info("HSET Redis device_regs mirror", "key", regKey, "val", string(val))
	return r.client.HSet(ctx, RedisKeyDeviceRegs, regKey, val).Err()
}

// HDelDeviceReg removes device registration metadata from Redis mirror
func (r *RedisService) HDelDeviceReg(ctx context.Context, nodeID string, ep int32) error {
	if r == nil || r.client == nil {
		return fmt.Errorf("control network Redis client is not initialized or offline")
	}
	regKey := fmt.Sprintf("%s:%d", nodeID, ep)
	log.Info("HDEL Redis device_regs mirror", "key", regKey)
	return r.client.HDel(ctx, RedisKeyDeviceRegs, regKey).Err()
}

// HSetUnassignedDevice mirrors catalog data of an unassigned device to Redis
func (r *RedisService) HSetUnassignedDevice(ctx context.Context, nodeID string, catalogJSON string) error {
	if r == nil || r.client == nil {
		return fmt.Errorf("control network Redis client is not initialized or offline")
	}
	log.Info("HSET Redis unassigned_devices", "node_id", nodeID)
	return r.client.HSet(ctx, RedisKeyUnassignedDevice, nodeID, catalogJSON).Err()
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

	log.Info("PUBLISH profile_updated event", "channel", RedisChannelProfileUpdated, "binary_size", len(data))
	return r.client.Publish(ctx, RedisChannelProfileUpdated, data).Err()
}

// PublishUserRoleUpdated broadcasts role changes to downstream services (e.g. Messenger)
func (r *RedisService) PublishUserRoleUpdated(ctx context.Context, userID, role string) error {
	if r == nil || r.client == nil {
		return fmt.Errorf("control network Redis client is not initialized or offline")
	}
	payload := map[string]string{
		"user_id": userID,
		"role":    role,
	}

	bytes, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to marshal role update payload: %w", err)
	}

	log.Info("PUBLISH user_role_updated event", "channel", RedisChannelUserRoleUpdated, "payload", string(bytes))
	return r.client.Publish(ctx, RedisChannelUserRoleUpdated, bytes).Err()
}

// PublishUnassignedNew broadcasts new device notification (upon Matter commissioning)
func (r *RedisService) PublishUnassignedNew(ctx context.Context, nodeID string, ep int32, clusters []*pbTypes.NodeCluster) error {
	if r == nil || r.client == nil {
		return fmt.Errorf("control network Redis client is not initialized or offline")
	}
	evt := &pbEvents.UnassignedDeviceEvent{
		NodeId:   nodeID,
		Ep:       ep,
		Clusters: clusters,
	}

	data, err := proto.Marshal(evt)
	if err != nil {
		return fmt.Errorf("failed to marshal UnassignedDeviceEvent: %w", err)
	}

	log.Info("PUBLISH unassigned_new event", "channel", RedisChannelUnassignedNew, "node_id", nodeID, "ep", ep)
	return r.client.Publish(ctx, RedisChannelUnassignedNew, data).Err()
}
