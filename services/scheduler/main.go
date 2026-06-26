package main

import (
	"context"
	"encoding/json"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	_ "time/tzdata" // 컨테이너에 tzdata 없어도 LoadLocation 동작(임베드 zoneinfo)

	"github.com/google/uuid"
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
	// household 미설정·Redis miss 시 fallback 타임존 (svc-scheduler §7)
	fallbackTimezone = "Asia/Seoul"
	// 미설정 시 Agent gRPC 기본값 (개발환경 UDS 경로)
	defaultAgentGRPC = "unix:/tmp/omnihub/agent-grpc.sock"
	householdKey     = "omnihub:state:home:household"
	triggerChannel   = "omnihub:event:automation:trigger_fired" // 정본(redis-keys §4·svc-scheduler §5)
	rulesUpdatedChan = "omnihub:event:automation:rules_updated" // 정본(redis-keys §4)
	// events-only manifest (gRPC 서버 없음 → sockets 생략, extension-contract §3.2)
	schedulerManifest = `{"name":"scheduler","version":"0.0.0-dev","tools":[],"events":["omnihub:event:automation:trigger_fired"],"context_contributions":{}}`
)

var log = logger.New("scheduler")

// X2 — Redis reconnect 콜백(redis-keys §11.6). go-redis OnConnect 가 (재)연결마다 발화
// → 소유 키(manifest) 재미러. gateway 패턴과 동형(센티넬 멱등 — OnConnect 는 풀 연결마다 발화).
var (
	reconnectCB func()
	reconnectMu sync.Mutex
)

func setReconnectCallback(cb func()) {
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

// Job 은 raw 트리거 표현을 보유한다. datetime.At 은 raw 문자열로 두고 tick 시점에
// configuredLocation 으로 파싱한다(timezone 재로드가 발화 시각에 반영되도록, S2).
type Job struct {
	RuleID             string
	Type               string // "cron" | "datetime" | "rrule"
	Expression         string // cron
	At                 string // datetime — raw ISO(로컬, offset 없을 수 있음)
	RRule              string // rrule — RFC 5545 iCal
	GracePeriodMinutes int    // datetime 발화 창 [at, at+grace] (S5)
}

type Scheduler struct {
	redisClient *redis.Client
	agentClient pbAgent.AgentServiceClient
	// 원자 스왑: rules_updated 시 writer 가 Store, ticker 가 Load (필드 재할당 race 방지)
	rulesMap atomic.Pointer[sync.Map]
	// configuredLocation — household.timezone 정본(§7), household_updated 시 재로드
	loc atomic.Pointer[time.Location]
}

type TriggerEvent struct {
	Type               string `json:"type"`
	Expression         string `json:"expression,omitempty"`
	At                 string `json:"at,omitempty"`
	GracePeriodMinutes int    `json:"grace_period_minutes,omitempty"`
	Rrule              string `json:"rrule,omitempty"`
}

func main() {
	log.Info("Starting Go 10-Second Tick Polling Scheduler Service")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// 1. Connect to Redis (제어망 Redis UDS → TCP fallback)
	var rdb *redis.Client
	if _, err := os.Stat(redisSocket); err == nil {
		log.Info("Connecting to Redis via UDS", "socket", redisSocket)
		rdb = redis.NewClient(&redis.Options{
			Addr: redisSocket, Network: "unix",
			OnConnect: func(_ context.Context, _ *redis.Conn) error { fireReconnect(); return nil },
		})
	} else {
		addr := os.Getenv("REDIS_ADDR")
		if addr == "" {
			addr = redisTCPAddr
		}
		log.Warn("Redis UDS socket not found, falling back to TCP", "socket", redisSocket, "tcp", addr)
		rdb = redis.NewClient(&redis.Options{
			Addr:      addr,
			OnConnect: func(_ context.Context, _ *redis.Conn) error { fireReconnect(); return nil },
		})
	}
	defer rdb.Close()

	pingCtx, pingCancel := context.WithTimeout(ctx, 5*time.Second)
	if err := rdb.Ping(pingCtx).Err(); err != nil {
		log.Error("CRITICAL: Failed to connect to Redis", "err", err, "event", "service.fatal")
		os.Exit(1)
	}
	pingCancel()

	s := &Scheduler{redisClient: rdb}
	s.rulesMap.Store(&sync.Map{})

	// X2 — reconnect 시 manifest 재미러 등록(health 는 StartHeartbeat 가 자동 복구).
	setReconnectCallback(func() { s.reMirrorManifest(context.Background()) })

	// 1.5 timezone 정본 로드 (§7·§10 step1.5) — household.timezone, miss 시 fallback
	s.loc.Store(s.loadLocation(ctx))

	// 2. SUBSCRIBE (유실 방지 위해 GetScheduledRules 前). rules_updated + household_updated(S2).
	go s.subscribeRulesUpdated(ctx)
	go s.subscribeHouseholdUpdated(ctx)

	// 2.5 Manifest 등록 (events-only). HSET 먼저, PUBLISH 이후.
	regCtx, regCancel := context.WithTimeout(ctx, 2*time.Second)
	if err := rdb.HSet(regCtx, "omnihub:sys:services", "scheduler", schedulerManifest).Err(); err != nil {
		log.Warn("Manifest HSET failed", "err", err)
	} else {
		_ = rdb.Publish(regCtx, "omnihub:event:sys:service_manifest", "scheduler").Err()
		log.Info("Manifest registered", "store", "omnihub:sys:services", "field", "scheduler", "event", "service.registered")
	}
	regCancel()

	// 3. Connect to Agent Service over gRPC (UDS 기본 / TCP 옵션)
	agentGRPC := os.Getenv("OMNIHUB_AGENT_GRPC")
	if agentGRPC == "" {
		agentGRPC = defaultAgentGRPC
	}
	agentTarget := transport.Resolve(agentGRPC).DialTarget()
	log.Info("Connecting to Agent Service", "target", agentTarget)
	conn, err := grpc.NewClient(agentTarget, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		log.Warn("Could not connect to Agent Service, starting with empty rules", "err", err)
	} else {
		defer conn.Close()
		s.agentClient = pbAgent.NewAgentServiceClient(conn)
	}

	// 4. Cold start initial rules sync
	s.syncInitialRules(ctx)

	// 5. Self-heartbeat (omnihub:sys:health:scheduler) + graceful 종료 시 DEL
	hbStop := health.StartHeartbeat(ctx, rdb, "scheduler", log)
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		sig := <-sigChan
		log.Info("Termination signal received, shutting down", "signal", sig, "event", "service.shutdown")
		cancel()
		dctx, dcancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = rdb.HDel(dctx, "omnihub:sys:services", "scheduler").Err()
		_ = rdb.Publish(dctx, "omnihub:event:sys:service_down", "scheduler").Err()
		dcancel()
		hbStop() // DEL omnihub:sys:health:scheduler
		os.Exit(0)
	}()

	// 6. Run the core Ticker Loop (10-second polling scan)
	s.runTickerLoop(ctx)
}

// reMirrorManifest re-registers scheduler's manifest after Redis loss (X2, redis-keys §11.6).
// 센티넬: 이미 존재하면 no-op(정상 재연결·풀 성장). 부재 = Redis 전체 유실 → 재HSET→PUBLISH(소유자 순서).
// (health 는 health.StartHeartbeat 가 주기 SET 으로 자동 복구하므로 여기선 manifest 만.)
func (s *Scheduler) reMirrorManifest(ctx context.Context) {
	c, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if ok, err := s.redisClient.HExists(c, "omnihub:sys:services", "scheduler").Result(); err == nil && ok {
		return
	}
	log.Info("Redis re-mirror (X2): manifest absent, re-registering scheduler", "event", "service.remirror")
	if err := s.redisClient.HSet(c, "omnihub:sys:services", "scheduler", schedulerManifest).Err(); err != nil {
		log.Warn("re-mirror manifest HSET failed", "err", err)
		return
	}
	_ = s.redisClient.Publish(c, "omnihub:event:sys:service_manifest", "scheduler").Err()
}

// loadLocation reads household.timezone (§7 정본). miss/오류 시 fallback(Asia/Seoul→UTC).
func (s *Scheduler) loadLocation(ctx context.Context) *time.Location {
	c, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	tz, err := s.redisClient.HGet(c, householdKey, "timezone").Result()
	if err != nil || tz == "" {
		tz = fallbackTimezone
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		log.Warn("Invalid timezone, falling back", "tz", tz, "err", err)
		if loc, err = time.LoadLocation(fallbackTimezone); err != nil {
			loc = time.UTC
		}
	}
	log.Info("Configured timezone loaded", "tz", loc.String())
	return loc
}

func (s *Scheduler) syncInitialRules(ctx context.Context) {
	if s.agentClient == nil {
		log.Info("gRPC Agent Client inactive, skipping initial sync")
		return
	}
	c, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	log.Info("Fetching initial active rules from Agent Service")
	resp, err := s.agentClient.GetScheduledRules(c, &pbAgent.GetScheduledRulesRequest{})
	if err != nil {
		log.Warn("GetScheduledRules failed, proceeding with empty schedule", "err", err)
		return
	}
	log.Info("Fetched rules for initial map", "count", len(resp.Rules))
	s.rebuildRulesMap(resp.Rules)
}

func (s *Scheduler) subscribeRulesUpdated(ctx context.Context) {
	pubsub := s.redisClient.Subscribe(ctx, rulesUpdatedChan)
	defer pubsub.Close()
	ch := pubsub.Channel()
	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-ch:
			if !ok {
				return
			}
			log.Info("Received rules_updated event, resyncing from Agent via gRPC")
			s.syncInitialRules(ctx)
		}
	}
}

// subscribeHouseholdUpdated reloads configuredLocation on timezone change (S2, §7·§10).
func (s *Scheduler) subscribeHouseholdUpdated(ctx context.Context) {
	pubsub := s.redisClient.Subscribe(ctx, "omnihub:event:home:household_updated")
	defer pubsub.Close()
	ch := pubsub.Channel()
	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-ch:
			if !ok {
				return
			}
			loc := s.loadLocation(ctx)
			s.loc.Store(loc)
			log.Info("household_updated received → timezone reloaded", "tz", loc.String(), "event", "schedule.timezone_reloaded")
		}
	}
}

// rebuildRulesMap builds a fresh sync.Map and atomically swaps it in. datetime 은 raw At 보존(tick 파싱).
func (s *Scheduler) rebuildRulesMap(rules []*pbAgent.ScheduledRule) {
	newMap := &sync.Map{}
	loc := s.loc.Load()

	for _, r := range rules {
		var events []TriggerEvent
		if err := json.Unmarshal([]byte(r.TriggerEvents), &events); err != nil {
			log.Error("Failed to unmarshal trigger events JSON", "rule_id", r.RuleId, "err", err, "raw", r.TriggerEvents)
			continue
		}
		for _, ev := range events {
			switch ev.Type {
			case "cron":
				newMap.Store(r.RuleId+":cron:"+ev.Expression, &Job{RuleID: r.RuleId, Type: "cron", Expression: ev.Expression})
				log.Info("Registered cron trigger", "rule_id", r.RuleId, "expr", ev.Expression)
			case "rrule":
				if ev.Rrule == "" {
					log.Error("rrule trigger missing rrule field", "rule_id", r.RuleId)
					continue
				}
				if _, perr := rrule.StrToRRule(ev.Rrule); perr != nil {
					log.Error("Invalid rrule string", "rule_id", r.RuleId, "rrule", ev.Rrule, "err", perr)
					continue
				}
				newMap.Store(r.RuleId+":rrule:"+ev.Rrule, &Job{RuleID: r.RuleId, Type: "rrule", RRule: ev.Rrule})
				log.Info("Registered rrule trigger", "rule_id", r.RuleId, "rrule", ev.Rrule)
			case "datetime":
				// raw At 보존 — 파싱 검증만(잘못된 형식 skip). 발화는 tick 창 [at, at+grace]가 평가.
				if _, perr := parseAt(ev.At, loc); perr != nil {
					log.Error("Failed to parse datetime at", "rule_id", r.RuleId, "at", ev.At, "err", perr)
					continue
				}
				// grace floor: grace_period_minutes 가 0(JSON omitempty·미지정)이면 발화 창이
				// [at, at]로 축소돼 10초 틱과 결코 일치하지 않아 datetime 규칙이 조용히 미발화한다.
				// 최소 1분으로 바닥을 깔아 적어도 한 틱 창을 보장한다(S5).
				graceMins := ev.GracePeriodMinutes
				if graceMins <= 0 {
					log.Warn("datetime grace_period_minutes ≤0 — flooring to 1 (avoid never-fire)",
						"rule_id", r.RuleId, "raw", ev.GracePeriodMinutes, "event", "scheduler.grace_floored")
					graceMins = 1
				}
				newMap.Store(r.RuleId+":datetime:"+ev.At, &Job{
					RuleID: r.RuleId, Type: "datetime", At: ev.At, GracePeriodMinutes: graceMins,
				})
				log.Info("Registered datetime trigger", "rule_id", r.RuleId, "at", ev.At, "grace_min", graceMins)
			}
		}
	}
	s.rulesMap.Store(newMap)
	log.Info("Rules map successfully rebuilt")
}

// parseAt parses a datetime "at" string in loc (offset 없으면 로컬 해석, 있으면 RFC3339).
func parseAt(at string, loc *time.Location) (time.Time, error) {
	t, err := time.ParseInLocation("2006-01-02T15:04:05", at, loc)
	if err == nil {
		return t, nil
	}
	t, err = time.Parse(time.RFC3339, at)
	if err != nil {
		return time.Time{}, err
	}
	return t.In(loc), nil
}

// runTickerLoop implements the occurrence-instant window firing model (svc-scheduler §8).
//   - cron/rrule: 창 (lastScan, now]  (cold start lastScan=now → 과거분 소급 없음, S3)
//   - datetime:   창 [at, at+grace]   (grace 내내 재시도, S5 B)
//   - firedCache 키 = rule@<occurrence-instant UTC> (DST fall-back 두 인스턴트 구분)
//   - 마킹은 PUBLISH 성공 후에만 (mark-after-success, 실패 시 다음 틱 재시도)
func (s *Scheduler) runTickerLoop(ctx context.Context) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()

	cronParser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)
	firedCache := make(map[string]bool)
	lastScan := time.Now().In(s.loc.Load())

	log.Info("Ticker loop initialized, starting 10-second scans")
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			loc := s.loc.Load()
			now := time.Now().In(loc)
			lastScan = lastScan.In(loc) // 재로드된 loc로 동일 인스턴트 재표현(robfig/cron loc 의존)

			s.rulesMap.Load().Range(func(key, value any) bool {
				job := value.(*Job)
				switch job.Type {
				case "datetime":
					at, err := parseAt(job.At, loc)
					if err != nil {
						return true
					}
					grace := time.Duration(job.GracePeriodMinutes) * time.Minute
					if !now.Before(at) && !now.After(at.Add(grace)) { // at <= now <= at+grace
						s.tryFire(ctx, job, at, firedCache)
					}
				case "cron":
					sched, err := cronParser.Parse(job.Expression)
					if err != nil {
						return true
					}
					if occ, fire := decideCron(sched, lastScan, now); fire { // (lastScan, now] + zero-value 가드
						s.tryFire(ctx, job, occ, firedCache)
					}
				case "rrule":
					r, err := rrule.StrToRRule(job.RRule)
					if err != nil {
						return true
					}
					occ := r.After(lastScan, false)
					if !occ.IsZero() && !occ.After(now) {
						s.tryFire(ctx, job, occ, firedCache)
					}
				}
				return true
			})

			lastScan = now // 반복 트리거 창 전진(PUBLISH 실패해도 전진 — 미발화분 S3 스킵)
			s.cleanExpiredCache(firedCache, now)
		}
	}
}

// decideCron 은 cron 발화 여부를 판정한다(창 (lastScan, now]). 불가능 표현(예 "0 0 30 2 *" = 2월 30일)은
// robfig/cron 이 5년 탐색 후 zero-value time.Time{} 을 반환하는데, zero(서기 1년)는 !zero.After(now)=true 라
// IsZero 가드가 없으면 garbage 1회 발화한다(rrule 경로엔 !occ.IsZero() 가드가 있으나 cron 경로엔 누락이 버그).
// zero 를 명시 가드해 rrule 과 동형으로 맞춘다.
func decideCron(sched cron.Schedule, lastScan, now time.Time) (time.Time, bool) {
	occ := sched.Next(lastScan)
	return occ, !occ.IsZero() && !occ.After(now)
}

// tryFire publishes TriggerFiredEvent and marks firedCache only on PUBLISH success (S5).
func (s *Scheduler) tryFire(ctx context.Context, job *Job, occ time.Time, firedCache map[string]bool) {
	cacheKey := job.RuleID + "@" + occ.UTC().Format(time.RFC3339)
	if firedCache[cacheKey] {
		return
	}

	// X5: 발화마다 root trace 생성(상류 Tyk 요청 없음 → correlation_id = request_id 자기 루트).
	// Agent가 계승해 자동화 실행·notify까지 인과 체인 유지 (svc-scheduler §5, ipc §8.5).
	rootTrace := uuid.NewString()
	evt := &pbEvents.TriggerFiredEvent{
		RuleId:      job.RuleID,
		TriggeredBy: job.Type,
		Expression:  job.Expression,
		At:          job.At,
		FiredAt:     time.Now().Format(time.RFC3339),
		Trace:       &pbEvents.TraceContext{RequestId: rootTrace, CorrelationId: rootTrace},
	}
	b, err := proto.Marshal(evt)
	if err != nil {
		log.Error("Failed to marshal TriggerFiredEvent", "err", err)
		return
	}
	if err := s.redisClient.Publish(ctx, triggerChannel, b).Err(); err != nil {
		log.Error("trigger_fired PUBLISH failed — marking deferred, retry next tick", "rule_id", job.RuleID, "err", err, "event", "trigger.publish_failed")
		return // firedCache 미마킹 → 같은 창에서 재시도
	}
	firedCache[cacheKey] = true
	log.Info("Trigger fired", "rule_id", job.RuleID, "type", job.Type, "occurrence", occ.Format(time.RFC3339), "trace", rootTrace, "channel", triggerChannel, "event", "trigger.fired")
}

// cleanExpiredCache evicts firedCache entries older than the horizon (키 = rule@<instant UTC>).
// 조기 evict해도 하위단(S4 DELETE-게이트·Cooldown)이 멱등 백스톱.
func (s *Scheduler) cleanExpiredCache(cache map[string]bool, now time.Time) {
	threshold := now.Add(-1 * time.Hour)
	for key := range cache {
		idx := -1
		for i := len(key) - 1; i >= 0; i-- {
			if key[i] == '@' {
				idx = i
				break
			}
		}
		if idx < 0 {
			continue
		}
		if t, err := time.Parse(time.RFC3339, key[idx+1:]); err == nil && t.Before(threshold) {
			delete(cache, key)
		}
	}
}
