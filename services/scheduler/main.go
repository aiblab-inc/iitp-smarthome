package main

import (
	"bytes"
	"container/heap"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"time"

	"github.com/redis/go-redis/v9"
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

// Job represents a single scheduled firing event
type Job struct {
	RuleID     string    `json:"rule_id"`
	Type       string    `json:"type"`
	Expression string    `json:"expression"`
	NextFireAt time.Time `json:"next_fire_at"`
}

// PriorityQueue implements container/heap interface for Job pointers
type PriorityQueue []*Job

func (pq PriorityQueue) Len() int           { return len(pq) }
func (pq PriorityQueue) Less(i, j int) bool { return pq[i].NextFireAt.Before(pq[j].NextFireAt) }
func (pq PriorityQueue) Swap(i, j int)      { pq[i], pq[j] = pq[j], pq[i] }
func (pq *PriorityQueue) Push(x any)        { *pq = append(*pq, x.(*Job)) }
func (pq *PriorityQueue) Pop() any {
	old := *pq
	n := len(old)
	item := old[n-1]
	*pq = old[0 : n-1]
	return item
}

type Scheduler struct {
	redisClient *redis.Client
	agentClient pbAgent.AgentServiceClient
	pq          *PriorityQueue
	rebuildChan chan []*pbAgent.ScheduledRule
}

func main() {
	log.Info("Starting Hybrid Scheduler Service")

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
	if err != nil {
		log.Warn("Could not connect to Agent Service, starting with empty rules", "err", err)
	} else {
		defer conn.Close()
	}

	var agentClient pbAgent.AgentServiceClient
	if conn != nil {
		agentClient = pbAgent.NewAgentServiceClient(conn)
	}

	pq := make(PriorityQueue, 0)
	heap.Init(&pq)

	s := &Scheduler{
		redisClient: rdb,
		agentClient: agentClient,
		pq:          &pq,
		rebuildChan: make(chan []*pbAgent.ScheduledRule, 10),
	}

	// 3. Start Redis Pub/Sub Subscription (RulesUpdatedEvent)
	go s.subscribeRulesUpdated()

	// 4. Cold start initial rules sync
	s.syncInitialRules()

	// 5. Run the core agnostic timer loop
	s.runTimerLoop()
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

	log.Info("Fetched rules for initial heap", "count", len(resp.Rules))
	s.rebuildChan <- resp.Rules
}

func (s *Scheduler) subscribeRulesUpdated() {
	pubsub := s.redisClient.Subscribe(context.Background(), "omnihub:event:agent:rules_updated")
	defer pubsub.Close()

	ch := pubsub.Channel()
	for msg := range ch {
		log.Info("Received rules_updated event")

		var event pbEvents.RulesUpdatedEvent
		if err := proto.Unmarshal([]byte(msg.Payload), &event); err != nil {
			log.Error("Failed to deserialize RulesUpdatedEvent", "err", err)
			continue
		}

		log.Info("Rebuilding timer heap", "rule_count", len(event.Rules))
		s.rebuildChan <- event.Rules
	}
}

func (s *Scheduler) runTimerLoop() {
	var timer *time.Timer
	var timerChan <-chan time.Time

	for {
		if s.pq.Len() == 0 {
			timerChan = nil
			log.Info("Timer heap empty, sleeping until rules arrive")
		} else {
			nextJob := (*s.pq)[0]
			duration := time.Until(nextJob.NextFireAt)
			if duration <= 0 {
				duration = 1 * time.Millisecond
			}
			timer = time.NewTimer(duration)
			timerChan = timer.C
		}

		select {
		case <-timerChan:
			job := heap.Pop(s.pq).(*Job)
			s.fireTrigger(job)

		case newRules := <-s.rebuildChan:
			if timer != nil {
				timer.Stop()
			}
			s.rebuildHeap(newRules)
		}
	}
}

func (s *Scheduler) rebuildHeap(rules []*pbAgent.ScheduledRule) {
	log.Info("Rebuilding agnostic timer heap")

	type RuleInput struct {
		RuleID        string `json:"rule_id"`
		TriggerEvents string `json:"trigger_events"`
	}
	type STDINPayload struct {
		Action   string      `json:"action"`
		Timezone string      `json:"timezone"`
		Rules    []RuleInput `json:"rules"`
	}

	inputRules := make([]RuleInput, 0, len(rules))
	for _, r := range rules {
		inputRules = append(inputRules, RuleInput{
			RuleID:        r.RuleId,
			TriggerEvents: r.TriggerEvents,
		})
	}

	payloadBytes, err := json.Marshal(STDINPayload{
		Action:   "parse_rules",
		Timezone: timezone,
		Rules:    inputRules,
	})
	if err != nil {
		log.Error("Failed to marshal payload for cron_helper", "err", err)
		return
	}

	respBytes, err := s.callCronHelper(payloadBytes)
	if err != nil {
		log.Error("Failed to execute cron_helper.py", "err", err)
		return
	}

	var parsedJobs []struct {
		RuleID     string `json:"rule_id"`
		Type       string `json:"type"`
		Expression string `json:"expression"`
		NextFireAt string `json:"next_fire_at"`
	}
	if err := json.Unmarshal(respBytes, &parsedJobs); err != nil {
		log.Error("Failed to unmarshal cron_helper response", "err", err, "raw", string(respBytes))
		return
	}

	newPQ := make(PriorityQueue, 0)
	heap.Init(&newPQ)

	for _, j := range parsedJobs {
		parsedTime, err := time.Parse(time.RFC3339, j.NextFireAt)
		if err != nil {
			log.Error("Failed to parse fire time", "time", j.NextFireAt, "err", err)
			continue
		}
		job := &Job{
			RuleID:     j.RuleID,
			Type:       j.Type,
			Expression: j.Expression,
			NextFireAt: parsedTime,
		}
		heap.Push(&newPQ, job)
		log.Info("Scheduled trigger", "rule_id", job.RuleID, "type", job.Type, "next_fire_at", job.NextFireAt.Format(time.RFC3339))
	}

	s.pq = &newPQ
	log.Info("Timer heap rebuilt", "job_count", s.pq.Len())
}

func (s *Scheduler) fireTrigger(job *Job) {
	log.Info("Trigger fired", "rule_id", job.RuleID, "type", job.Type, "scheduled_at", job.NextFireAt.Format(time.RFC3339))

	firedEvent := &pbEvents.TriggerFiredEvent{
		RuleId:      job.RuleID,
		TriggeredBy: job.Type,
		Expression:  job.Expression,
		At:          job.NextFireAt.Format(time.RFC3339),
		FiredAt:     time.Now().Format(time.RFC3339),
	}

	eventBytes, err := proto.Marshal(firedEvent)
	if err != nil {
		log.Error("Failed to marshal TriggerFiredEvent", "err", err)
	} else {
		if err := s.redisClient.Publish(context.Background(), "omnihub:event:scheduler:trigger_fired", eventBytes).Err(); err != nil {
			log.Error("Failed to publish trigger_fired event", "err", err)
		} else {
			log.Info("Published trigger_fired event", "rule_id", job.RuleID)
		}
	}

	if job.Type == "cron" {
		type STDINPayload struct {
			Action         string `json:"action"`
			Timezone       string `json:"timezone"`
			CronExpression string `json:"cron_expression"`
			CurrentTime    string `json:"current_time"`
		}

		payloadBytes, _ := json.Marshal(STDINPayload{
			Action:         "next_fire",
			Timezone:       timezone,
			CronExpression: job.Expression,
			CurrentTime:    job.NextFireAt.Format(time.RFC3339),
		})

		respBytes, err := s.callCronHelper(payloadBytes)
		if err != nil {
			log.Error("Failed to call next_fire helper", "err", err)
			return
		}

		var parsedResp struct {
			NextFireAt string `json:"next_fire_at"`
			Error      string `json:"error"`
		}
		if err := json.Unmarshal(respBytes, &parsedResp); err != nil || parsedResp.Error != "" {
			log.Error("Failed to parse next_fire response", "err", err, "payload_error", parsedResp.Error)
			return
		}

		nextTime, err := time.Parse(time.RFC3339, parsedResp.NextFireAt)
		if err != nil {
			log.Error("Failed to parse next fire time", "err", err)
			return
		}

		job.NextFireAt = nextTime
		heap.Push(s.pq, job)
		log.Info("Re-scheduled recurring rule", "rule_id", job.RuleID, "next_fire_at", job.NextFireAt.Format(time.RFC3339))
	}
}

func (s *Scheduler) callCronHelper(payload []byte) ([]byte, error) {
	cmd := exec.Command("uv", "run", "python", "cron_helper.py")
	cmd.Dir = "services/scheduler"

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("stdin pipe failed: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("cmd start failed: %w", err)
	}

	if _, err := stdin.Write(payload); err != nil {
		return nil, fmt.Errorf("stdin write failed: %w", err)
	}
	stdin.Close()

	if err := cmd.Wait(); err != nil {
		return nil, fmt.Errorf("cron_helper exited with error: %w, stderr: %s", err, stderr.String())
	}

	return stdout.Bytes(), nil
}
