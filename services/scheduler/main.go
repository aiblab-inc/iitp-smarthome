package main

import (
	"context"
	"encoding/json"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/robfig/cron/v3"
	rrule "github.com/teambition/rrule-go"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/proto"

	pbAgent "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/agent"
	pbEvents "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/events"
	"github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/shared-go/health"
	"github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/shared-go/logger"
	"github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/shared-go/transport"
)

const (
	redisSocket  = "/tmp/omnihub/redis.sock"
	redisTCPAddr = "127.0.0.1:6379"
	timezone     = "Asia/Seoul"
	// 미설정 시 Agent gRPC 기본값 (개발환경 UDS 경로)
	defaultAgentGRPC = "unix:/tmp/omnihub/agent-grpc.sock"
	// events-only manifest (gRPC 서버 없음 → sockets 생략, extension-contract §3.2)
	schedulerManifest = `{"name":"scheduler","version":"1.0.0","tools":[],"events":["omnihub:event:scheduler:trigger_fired"],"context_contributions":{}}`
)

var log = logger.New("scheduler")

type Job struct {
	RuleID     string `json:"rule_id"`
	Type       string `json:"type"`       // "cron" | "datetime" | "rrule"
	Expression string `json:"expression"` // cron type
	At         string `json:"at"`         // datetime type ISO8601
	RRule string `json:"rrule"` // rrule type — full iCal string: "DTSTART;TZID=...:...\nRRULE:..."
}

type Scheduler struct {
	redisClient *redis.Client
	agentClient pbAgent.AgentServiceClient
	rulesMap    *sync.Map
}

type TriggerEvent struct {
	Type               string `json:"type"`
	Expression         string `json:"expression,omitempty"`
	At                 string `json:"at,omitempty"`
	GracePeriodMinutes int    `json:"grace_period_minutes,omitempty"`
	Rrule string `json:"rrule,omitempty"` // rrule type — full iCal string
}

func main() {
	log.Info("Starting Go 10-Second Tick Polling Scheduler Service")

	// 1. Connect to Redis (제어망 Redis UDS → TCP fallback)
	var rdb *redis.Client
	if _, err := os.Stat(redisSocket); err == nil {
		log.Info("Connecting to Redis via UDS", "socket", redisSocket)
		rdb = redis.NewClient(&redis.Options{
			Addr:    redisSocket,
			Network: "unix",
		})
	} else {
		addr := os.Getenv("REDIS_ADDR")
		if addr == "" {
			addr = redisTCPAddr
		}
		log.Warn("Redis UDS socket not found, falling back to TCP", "socket", redisSocket, "tcp", addr)
		rdb = redis.NewClient(&redis.Options{
			Addr: addr,
		})
	}
	defer rdb.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	if err := rdb.Ping(ctx).Err(); err != nil {
		log.Error("CRITICAL: Failed to connect to Redis", "err", err)
		os.Exit(1)
	}
	cancel()

	// 1.5. Manifest 등록 (events-only — extension-contract §3.2). HSET 먼저, PUBLISH 이후(DM4).
	regCtx, regCancel := context.WithTimeout(context.Background(), 2*time.Second)
	if err := rdb.HSet(regCtx, "omnihub:sys:services", "scheduler", schedulerManifest).Err(); err != nil {
		log.Warn("Manifest HSET failed", "err", err)
	} else {
		_ = rdb.Publish(regCtx, "omnihub:event:sys:service_manifest", "scheduler").Err()
		log.Info("Manifest registered", "store", "omnihub:sys:services", "field", "scheduler")
	}
	regCancel()

	// 2. Connect to Agent Service over gRPC (UDS 기본 / TCP 옵션)
	agentGRPC := os.Getenv("OMNIHUB_AGENT_GRPC")
	if agentGRPC == "" {
		agentGRPC = defaultAgentGRPC
	}
	agentTarget := transport.Resolve(agentGRPC).DialTarget()
	log.Info("Connecting to Agent Service", "target", agentTarget)
	conn, err := grpc.NewClient(
		agentTarget,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	var agentClient pbAgent.AgentServiceClient
	if err != nil {
		log.Warn("Could not connect to Agent Service, starting with empty rules", "err", err)
	} else {
		defer conn.Close()
		agentClient = pbAgent.NewAgentServiceClient(conn)
	}

	rulesMap := &sync.Map{}
	s := &Scheduler{
		redisClient: rdb,
		agentClient: agentClient,
		rulesMap:    rulesMap,
	}

	// 3. Start Redis Pub/Sub Subscription (RulesUpdatedEvent)
	go s.subscribeRulesUpdated()

	// 4. Cold start initial rules sync
	s.syncInitialRules()

	// 5. Self-heartbeat (omnihub:sys:health:scheduler) + graceful 종료 시 DEL
	hbStop := health.StartHeartbeat(context.Background(), rdb, "scheduler", log)
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		sig := <-sigChan
		log.Info("Termination signal received, shutting down", "signal", sig)
		// graceful: manifest HDEL + service_down PUBLISH (matter/kma 동일 패턴)
		dctx, dcancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = rdb.HDel(dctx, "omnihub:sys:services", "scheduler").Err()
		_ = rdb.Publish(dctx, "omnihub:event:sys:service_down", "scheduler").Err()
		dcancel()
		hbStop() // DEL omnihub:sys:health:scheduler
		os.Exit(0)
	}()

	// 6. Run the core Ticker Loop (10-second polling scan)
	s.runTickerLoop()
}

func (s *Scheduler) syncInitialRules() {
	if s.agentClient == nil {
		log.Info("gRPC Agent Client inactive, skipping initial sync")
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	log.Info("Fetching initial active rules from Agent Service")
	resp, err := s.agentClient.GetScheduledRules(ctx, &pbAgent.GetScheduledRulesRequest{})
	if err != nil {
		log.Warn("GetScheduledRules failed, proceeding with empty schedule", "err", err)
		return
	}

	log.Info("Fetched rules for initial map", "count", len(resp.Rules))
	s.rebuildRulesMap(resp.Rules)
}

func (s *Scheduler) subscribeRulesUpdated() {
	pubsub := s.redisClient.Subscribe(context.Background(), "omnihub:event:agent:rules_updated")
	defer pubsub.Close()

	ch := pubsub.Channel()
	for range ch {
		log.Info("Received rules_updated event, resyncing from Agent via gRPC")
		s.syncInitialRules()
	}
}

func (s *Scheduler) rebuildRulesMap(rules []*pbAgent.ScheduledRule) {
	// 1. Create a fresh map to atomic swap
	newMap := &sync.Map{}
	tzName := os.Getenv("TZ")
	if tzName == "" {
		tzName = timezone
	}
	loc, err := time.LoadLocation(tzName)
	if err != nil {
		loc = time.Local
	}
	now := time.Now().In(loc)

	for _, r := range rules {
		var events []TriggerEvent
		if err := json.Unmarshal([]byte(r.TriggerEvents), &events); err != nil {
			log.Error("Failed to unmarshal trigger events JSON", "rule_id", r.RuleId, "err", err, "raw", r.TriggerEvents)
			continue
		}

		for _, ev := range events {
			if ev.Type == "cron" {
				job := &Job{
					RuleID:     r.RuleId,
					Type:       "cron",
					Expression: ev.Expression,
				}
				newMap.Store(r.RuleId+":cron:"+ev.Expression, job)
				log.Info("Registered cron trigger", "rule_id", r.RuleId, "expr", ev.Expression)

			} else if ev.Type == "rrule" {
				if ev.Rrule == "" {
					log.Error("rrule trigger missing rrule field", "rule_id", r.RuleId)
					continue
				}
				if _, parseErr := rrule.StrToRRule(ev.Rrule); parseErr != nil {
					log.Error("Invalid rrule string", "rule_id", r.RuleId, "rrule", ev.Rrule, "err", parseErr)
					continue
				}
				job := &Job{
					RuleID: r.RuleId,
					Type:   "rrule",
					RRule:  ev.Rrule,
				}
				newMap.Store(r.RuleId+":rrule:"+ev.Rrule, job)
				log.Info("Registered rrule trigger", "rule_id", r.RuleId, "rrule", ev.Rrule)

			} else if ev.Type == "datetime" {
				parsedTime, err := time.ParseInLocation("2006-01-02T15:04:05", ev.At, loc)
				if err != nil {
					parsedTime, err = time.Parse(time.RFC3339, ev.At)
					if err != nil {
						log.Error("Failed to parse datetime at", "rule_id", r.RuleId, "at", ev.At, "err", err)
						continue
					}
				}
				parsedTime = parsedTime.In(loc)

				gracePeriod := time.Duration(ev.GracePeriodMinutes) * time.Minute
				if parsedTime.Before(now) {
					if ev.GracePeriodMinutes > 0 && parsedTime.Add(gracePeriod).After(now) {
						log.Info("Datetime trigger is in the past but within grace period. Firing immediately.", "rule_id", r.RuleId, "at", parsedTime)
						// Immediate firing
						s.fireTrigger(&Job{
							RuleID: r.RuleId,
							Type:   "datetime",
							At:     parsedTime.Format(time.RFC3339),
						})
					} else {
						log.Warn("Datetime trigger is in the past and exceeds grace period, skipping", "rule_id", r.RuleId, "at", parsedTime)
					}
				} else {
					job := &Job{
						RuleID: r.RuleId,
						Type:   "datetime",
						At:     parsedTime.Format(time.RFC3339),
					}
					newMap.Store(r.RuleId+":datetime:"+ev.At, job)
					log.Info("Registered datetime trigger", "rule_id", r.RuleId, "fire_at", parsedTime.Format(time.RFC3339))
				}
			}
		}
	}

	// 2. Atomic Swap the pointer
	s.rulesMap = newMap
	log.Info("Rules map successfully rebuilt")
}

func (s *Scheduler) runTickerLoop() {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()

	tzName := os.Getenv("TZ")
	if tzName == "" {
		tzName = timezone
	}
	loc, err := time.LoadLocation(tzName)
	if err != nil {
		loc = time.Local
	}

	cronParser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)
	firedCache := make(map[string]bool)

	log.Info("Ticker loop initialized, starting 10-second scans")
	for range ticker.C {
		now := time.Now().In(loc)
		currentMinuteStr := now.Format("2006-01-02T15:04")

		s.rulesMap.Range(func(key, value any) bool {
			job := value.(*Job)

			// 1. Handle datetime (one-shot) trigger
			if job.Type == "datetime" {
				jobTime, err := time.ParseInLocation(time.RFC3339, job.At, loc)
				if err == nil {
					if jobTime.Format("2006-01-02T15:04") == currentMinuteStr {
						cacheKey := job.RuleID + ":" + currentMinuteStr
						if !firedCache[cacheKey] {
							firedCache[cacheKey] = true
							s.fireTrigger(job)
							// Delete datetime rule from map after firing
							s.rulesMap.Delete(key)
						}
					}
				}
			}

			// 2. Handle rrule trigger
			if job.Type == "rrule" {
				r, err := rrule.StrToRRule(job.RRule)
				if err == nil {
					nextTime := r.After(now.Add(-1*time.Minute), false)
					if !nextTime.IsZero() && nextTime.In(loc).Format("2006-01-02T15:04") == currentMinuteStr {
						cacheKey := job.RuleID + ":" + currentMinuteStr
						if !firedCache[cacheKey] {
							firedCache[cacheKey] = true
							s.fireTrigger(job)
						}
					}
				}
			}

			// 3. Handle recurring cron trigger
			if job.Type == "cron" {
				sched, err := cronParser.Parse(job.Expression)
				if err == nil {
					// Check if next scheduled fire time matches the current minute
					// Next(now - 1min) yields the next firing time from just before the current minute
					nextTime := sched.Next(now.Add(-1 * time.Minute)).In(loc)
					if nextTime.Format("2006-01-02T15:04") == currentMinuteStr {
						cacheKey := job.RuleID + ":" + currentMinuteStr
						if !firedCache[cacheKey] {
							firedCache[cacheKey] = true
							s.fireTrigger(job)
						}
					}
				}
			}
			return true
		})

		// Clean old fired cache entries to avoid memory leak (keep last 5 minutes)
		s.cleanExpiredCache(firedCache, now, loc)
	}
}

func (s *Scheduler) cleanExpiredCache(cache map[string]bool, now time.Time, loc *time.Location) {
	threshold := now.Add(-5 * time.Minute)
	for key := range cache {
		// key format is "rule_id:YYYY-MM-DDThh:mm"
		// Find colon separating rule_id from timestamp
		var timestampPart string
		for i := len(key) - 1; i >= 0; i-- {
			if key[i] == ':' {
				timestampPart = key[i+1:]
				break
			}
		}
		if timestampPart != "" {
			t, err := time.ParseInLocation("2006-01-02T15:04", timestampPart, loc)
			if err == nil && t.Before(threshold) {
				delete(cache, key)
			}
		}
	}
}

func (s *Scheduler) fireTrigger(job *Job) {
	log.Info("Trigger fired", "rule_id", job.RuleID, "type", job.Type)

	firedEvent := &pbEvents.TriggerFiredEvent{
		RuleId:      job.RuleID,
		TriggeredBy: job.Type,
		Expression:  job.Expression,
		At:          job.At,
		FiredAt:     time.Now().Format(time.RFC3339),
	}

	eventBytes, err := proto.Marshal(firedEvent)
	if err != nil {
		log.Error("Failed to marshal TriggerFiredEvent", "err", err)
		return
	}

	if err := s.redisClient.Publish(context.Background(), "omnihub:event:scheduler:trigger_fired", eventBytes).Err(); err != nil {
		log.Error("Failed to publish trigger_fired event", "err", err)
	} else {
		log.Info("Successfully published trigger_fired event", "rule_id", job.RuleID)
	}
}
