package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/robfig/cron/v3"
	rrule "github.com/teambition/rrule-go"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/proto"

	pbAgent "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/agent"
	pbEvents "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/events"
	"github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/shared-go/logger"
)

const (
	agentSocket  = "/tmp/omnihub/agent-grpc.sock"
	redisSocket  = "/tmp/omnihub/redis.sock"
	redisTCPAddr = "127.0.0.1:6379"
	timezone     = "Asia/Seoul"
)

var log = logger.New("scheduler")

type Job struct {
	RuleID     string `json:"rule_id"`
	Type       string `json:"type"`       // "cron" | "datetime" | "rrule"
	Expression string `json:"expression"` // cron type
	At         string `json:"at"`         // datetime type ISO8601
	Dtstart    string `json:"dtstart"`    // rrule type — UTC format "20060102T150405Z"
	RRule      string `json:"rrule"`      // rrule type — e.g. "FREQ=DAILY;UNTIL=20261226T235959Z"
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
	Dtstart            string `json:"dtstart,omitempty"` // rrule type
	Rrule              string `json:"rrule,omitempty"`   // rrule type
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
		log.Warn("Redis UDS socket not found, falling back to TCP", "socket", redisSocket, "tcp", redisTCPAddr)
		rdb = redis.NewClient(&redis.Options{
			Addr: redisTCPAddr,
		})
	}
	defer rdb.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	if err := rdb.Ping(ctx).Err(); err != nil {
		log.Error("CRITICAL: Failed to connect to Redis", "err", err)
		os.Exit(1)
	}
	cancel()

	// 2. Connect to Agent Service over UDS gRPC
	log.Info("Connecting to Agent Service over UDS", "socket", agentSocket)
	conn, err := grpc.NewClient(
		fmt.Sprintf("unix://%s", agentSocket),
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

	// 5. Run the core Ticker Loop (10-second polling scan)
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
	loc, err := time.LoadLocation(timezone)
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
				if ev.Dtstart == "" || ev.Rrule == "" {
					log.Error("rrule trigger missing dtstart or rrule fields", "rule_id", r.RuleId)
					continue
				}
				dtstart, parseErr := time.ParseInLocation("2006-01-02T15:04:05", ev.Dtstart, loc)
				if parseErr != nil {
					dtstart, parseErr = time.Parse(time.RFC3339, ev.Dtstart)
					if parseErr != nil {
						log.Error("Failed to parse rrule dtstart", "rule_id", r.RuleId, "dtstart", ev.Dtstart, "err", parseErr)
						continue
					}
				}
				dtstartUTC := dtstart.UTC().Format("20060102T150405Z")
				fullRuleStr := fmt.Sprintf("DTSTART:%s\nRRULE:%s", dtstartUTC, ev.Rrule)
				if _, parseErr = rrule.StrToRRule(fullRuleStr); parseErr != nil {
					log.Error("Invalid rrule string", "rule_id", r.RuleId, "rrule", ev.Rrule, "err", parseErr)
					continue
				}
				job := &Job{
					RuleID:  r.RuleId,
					Type:    "rrule",
					Dtstart: dtstartUTC,
					RRule:   ev.Rrule,
				}
				newMap.Store(r.RuleId+":rrule:"+ev.Rrule, job)
				log.Info("Registered rrule trigger", "rule_id", r.RuleId, "dtstart", dtstartUTC, "rrule", ev.Rrule)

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

	loc, err := time.LoadLocation(timezone)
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
				fullRuleStr := fmt.Sprintf("DTSTART:%s\nRRULE:%s", job.Dtstart, job.RRule)
				r, err := rrule.StrToRRule(fullRuleStr)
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
