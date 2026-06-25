# Scheduler 서비스 설계

> 기술 스택: Go (Golang) 단일 데몬 아키텍처 (`github.com/robfig/cron/v3` 패키지 사용) · Redis Pub/Sub · gRPC Client  
> 관련 문서: [ipc-contracts.md](ipc-contracts.md), [flow-scheduling.md](flow-scheduling.md)

---

## 1. 역할과 존재 이유

자동화 트리거는 성격에 따라 처리 위치가 나뉜다.

| 트리거 종류 | 처리 위치 | 이유 |
|---|---|---|
| `attribute_changed`, `weather` (반응형) | Agent 내부 AutomationEngine | Agent가 이미 수신 중인 Redis 이벤트를 직접 활용 |
| `cron`, `datetime` (시간 기반) | **Scheduler Service (별도 프로세스)** | 타이머 루프와 rrule 계산을 Agent 이벤트 루프 밖으로 격리 |

Scheduler는 Agent 내부 데이터를 소비하는 라우팅 레이어가 아니라, **시간 이벤트를 생산하는 독립 외부 서비스**다.

특히, Go의 초정밀 하드웨어 클록 타이머와 `github.com/robfig/cron/v3` 기반의 네이티브 크론 파싱을 단일 Go 프로세스에서 온전히 통합 수행하는 **초경량 데몬 아키텍처**로 구동된다.

---

## 2. 통신 구성

Scheduler는 gRPC 서버를 갖지 않는다. Redis 이벤트 발행 전용 서비스다.

| 방향 | 방식 | 내용 |
|---|---|---|
| 발행 | Redis PUBLISH | `omnihub:event:automation:trigger_fired` |
| 구독 | Redis SUBSCRIBE | `omnihub:event:automation:rules_updated` · `omnihub:event:home:household_updated`(타임존 변경 → Location 재초기화, S2) |
| 초기화 | gRPC 클라이언트 | `AgentService.GetScheduledRules` 동기 호출 |

---

## 3. Service Manifest 등록

서비스 기동 시 Redis에 manifest를 등록한다. 상세 규칙은 [extension-contract.md](extension-contract.md) 참조.

```json
{
  "name": "scheduler",
  "version": "0.0.0-dev",
  "tools": [],
  "events": ["omnihub:event:automation:trigger_fired"],
  "context_contributions": {}
}
```

> 패키지 버전은 `0.0.0-dev` 고정(CLAUDE.md 확정규격, 릴리스 시 교체)이다. 코드(`services/scheduler/main.go:41`)도 `0.0.0-dev`로 정합(과거 `"1.0.0"` outlier 정정 완료).

---

## 4. 지원 트리거 유형

| type | 예시 | 비고 |
|---|---|---|
| `cron` | `{ "type": "cron", "expression": "0 18 * * 1-5" }` | Go 네이티브 `robfig/cron` v3 라이브러리로 파싱, 반복 발화 |
| `datetime` | `{ "type": "datetime", "at": "2026-06-01T08:00:00", "grace_period_minutes": 15 }` | 1회성. 발화 후 **Agent가 규칙 행을 원자 소비(DELETE)** — Scheduler는 무상태라 DB 미접근(삭제 주체=Agent, S4). 재시작 시 유예 시간 내 소급 가능(미소비 시) |
| `rrule` | `{ "type": "rrule", "rrule": "DTSTART;TZID=Asia/Seoul:20260601T080000\nRRULE:FREQ=WEEKLY;BYDAY=MO,WE,FR" }` | RFC 5545 iCal 문자열. `github.com/teambition/rrule-go` 라이브러리로 파싱, 반복 발화 |

그 외 항목(`type=event` — 반응형 Unified DSL, `db-schema.md §3.1`)은 Agent 내부 AutomationEngine이 처리한다. Scheduler는 무시한다.

---

## 5. trigger_fired 이벤트 규약

타이머 발화 시 Redis `omnihub:event:automation:trigger_fired`로 `TriggerFiredEvent` proto를 직렬화하여 발행한다.

> **Trace 루트 생성(D23-6 X5)**: Scheduler 발화는 상류 Tyk 요청이 없으므로 **발화마다 root trace를 생성**(`correlation_id = request_id` 자기 루트)해 `TriggerFiredEvent.trace`에 stamp한다 → Agent가 계승해 자동화 실행·notify까지 인과 체인 유지. 정본 `ipc-contracts.md §8.5`(필드 추가는 D22).

| 필드 | 타입 | 설명 |
|---|---|---|
| `rule_id` | string | 발화 대상 자동화 규칙 ID |
| `triggered_by` | string | `"cron"` \| `"datetime"` \| `"rrule"` |
| `expression` | string | cron 표현식 (cron 타입만) |
| `at` | string | 예약 시각 ISO 8601 (datetime 타입만) |
| `fired_at` | string | 실제 발화 시각 ISO 8601 |

> `triggered_by`의 유효값은 `"cron" | "datetime" | "rrule"`이다(D23-3 S6에서 `events.proto`·`ipc-contracts.md` 주석 정렬 완료).

**Agent의 수신 처리 (Graceful ignore):**
```
trigger_fired 수신 → rule_id로 automation_rules SQLite 조회
  → 미존재: 경고 로그 후 종료 (삭제된 규칙 소급 실행 없음)
  → 존재: automation_graph 실행
```

---

## 6. 스케줄러 라이프사이클 및 실시간 동기화

### 6.1 Cold Start 시 인메모리 맵 빌드 및 과거 예약 소급 처리
Scheduler 기동 시 `AgentService.GetScheduledRules` gRPC 인터페이스를 호출해 최신 규칙 목록을 일괄 가져온 후 다음과 같이 인메모리 예약 규칙 맵을 구성합니다.

1. **cron·rrule 트리거 (반복성)**: 규칙을 인메모리 맵에 등록하고 10초 주기 스캔 루프에서 파서(`robfig/cron/v3` / `teambition/rrule-go`)로 발화 창 `(lastScan, now]`을 매칭합니다. cold start 시 `lastScan`을 `now`로 초기화하므로 과거분을 소급하지 않고 다음 도래분부터 발화합니다(미발화 보상은 S3 소관).
2. **datetime 트리거 (Grace Period 적용)**: 별도 소급 코드 없이 §8 발화 창 `[at, at+grace_period]`가 cold start 직후 첫 틱에서 그대로 평가됩니다(S5 정본화).
   * 예약 시각(`at`)이 과거여도 `at + grace_period >= now`이면 창 안이라 기동 즉시 발화 이벤트를 발행합니다(grace 소급 = 살아있는 동안의 grace 재시도와 동일 메커니즘 — §9 S5).
   * 유예 시간을 초과한(`now > at + grace_period`) 과거의 일회성 예약은 창 밖이라 발화하지 않고 스킵합니다.

### 6.2 실시간 갱신 (규칙 CRUD 시)

```
Agent가 automation_rule CRUD 완료
  → Redis PUBLISH omnihub:event:automation:rules_updated  (빈 신호 — 페이로드 운반 없음)

Scheduler (SUBSCRIBE)
  → 신호 수신 → gRPC AgentService.GetScheduledRules 로 전체 규칙 재조회(pull-refetch)
  → 인메모리 규칙 맵 전체를 새로 빌드 후 1회 동적 교체(atomic Swap)
```

규칙은 이벤트 페이로드로 push 되지 않고, 신호가 **gRPC pull 재조회를 트리거**한다(`main.go:244-257` `subscribeRulesUpdated` 는 `case _, ok := <-ch:` 로 페이로드를 폐기하고 `syncInitialRules` → `GetScheduledRules` 호출). 이는 cold start 동기화 경로(§6.1)와 동일 코드를 재사용하는 의도된 견고 패턴으로, 유실 방지를 위해 SUBSCRIBE 가 `GetScheduledRules` 보다 먼저 수립되고(§10 step2), 재조회 결과를 신선한 맵으로 원자 스왑(atomic swap)한다. delta 계산이나 복잡한 동시성 인터럽트(Timer Stop) 없이 규칙 맵 전체를 즉시 간결하게 교체한다.

> **proto 노트:** `RulesUpdatedEvent.rules` 필드는 현재 **미사용(legacy)**이다. push(이벤트에 전체 목록 운반) 대신 신호+gRPC pull 모델을 채택했기 때문이며, 채널에는 빈 신호만 발행한다. 기능은 정상·구현 완료(미구현 아님)이다.

---

## 7. Timezone 설정

모든 cron/datetime/rrule 트리거의 기준 시간대는 **`omnihub:state:home:household.timezone`을 단일 정본으로 소비**한다(DESIGN D2 §953·§965, D23-3 S2). 주소·타임존은 Gateway가 소유하고(온보딩 ③ `PUT /api/household`로 사용자 설정), 서비스별 `config.yaml`·`TZ` env로 분산 관리하지 않는다(D2가 폐기한 정합성 위반). 서버 localtime에도 의존하지 않는다.

- **정본**: cold start 시 Redis `state:home:household.timezone`을 읽어 `configuredLocation`을 구성한다.
- **fallback**: 온보딩 전(household 미설정)·Redis miss 시 `"Asia/Seoul"` 하드코딩 기본값.
- **변경 전파**: `omnihub:event:home:household_updated` 구독 → 타임존 재로드 후 타이머 Location 재초기화(무중단, §2·§10). 서버·배포 환경 타임존 변경과 무관.
- `config.yaml`·`TZ` env는 사용하지 않는다.

```
# 타임존은 코드/배포 설정이 아니라 사용자가 온보딩에서 설정 → household.timezone
PUT /api/household { "timezone": "America/New_York", ... }   # 예: 서울 외 지역
```

- `cron` 표현식: `robfig/cron` v3 표준 스펙 준수 (5필드 또는 옵션에 따라 초 단위 지원). 파싱 시 `configuredLocation`을 주입하여 동작.
- `datetime.at` 필드: offset이 없는 값은 `configuredLocation` 기준으로 로컬 타임 해석.
- DST 경계(존재하지 않는/중복되는 시각)·윤일·월말 발화 의미는 **§8.1 발화 경계 계약** 참조.

---

## 8. 타이머 루프 구조 (Go Ticker Implementation)

동적 힙 스왑 및 복잡한 고루틴 인터럽트 처리를 완전히 생략하고 안정성을 보장하기 위해, **10초 주기로 메모리 맵 전체를 스캔하는 인메모리 틱 폴링(Tick Polling)** 구조를 구현한다.

> **틱 지연 내성 (D23-3 S6):** 발화 판정이 occurrence-instant 창 매칭(반복=`(lastScan, now]`, datetime=`[at, at+grace]`, §8.1·S5)이므로 **틱이 목표 분 안에 착지할 필요가 없다**. 틱이 지연돼 한 회차를 건너뛰어도 다음 틱의 창이 경과 구간을 포함해 그 occurrence를 잡는다(구 `Format("15:04")` exact-minute 매칭의 "그 분에 틱 미착지 시 분 전체 누락" 취약점 제거). 한 지연 창에 다중 회차가 겹치면 반복 트리거는 fire-once(최신 1회) — 의도된 S3 late-fire 몰림 방지.

```go
package main

import (
	"context"
	"sync"
	"time"
)

type Job struct {
	RuleID             string `json:"rule_id"`
	Type               string `json:"type"`                 // "cron" | "datetime" | "rrule"
	Expression         string `json:"expression"`           // cron type
	At                 string `json:"at"`                   // datetime type ISO8601
	Rrule              string `json:"rrule"`                // rrule type (RFC 5545 iCal, DTSTART;TZID 포함)
	GracePeriodMinutes int    `json:"grace_period_minutes"` // datetime 전용 — 발화 창 [at, at+grace] (S5)
}

// 발화 판정은 "occurrence 인스턴트가 발화 창에 드는가"로 통일한다(§8.1 정본).
//   - cron/rrule (반복):  창 = (lastScan, now]  — cold start 시 lastScan=now 라 과거분 소급 없음(S3 no-catch-up)
//   - datetime (1회성):   창 = [at, at+grace]   — 발화 분을 놓쳐도 살아있는 동안 grace 내내 재시도(S5 B)
// firedCache 키 = occurrence 인스턴트(UTC) — 벽시계 분-문자열이 아니다(DST fall-back의 두 인스턴트를 구분, §8.1).
// 마킹은 PUBLISH 성공(err==nil) 후에만 한다 → 실패 시 다음 틱이 같은 창에서 재시도(분/창 내 무료 재시도, S5).
// firedCache는 best-effort 중복 억제일 뿐 멱등 경계가 아니다 — 진짜 at-most-once는 하위단이 책임진다
//   (datetime=Agent DELETE-게이트 S4, cron/rrule control=60s Cooldown §852, notify=payload dedup, direct_control=best-effort).
func TickerLoop(ctx context.Context, rulesMap *sync.Map, rdb *redis.Client) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()

	// 중복 발화 억제 캐시. key: "rule_id@<occurrence-instant UTC RFC3339>"
	firedCache := make(map[string]bool)
	lastScan := time.Now().In(configuredLocation) // cold start: 반복 트리거 과거분 소급 안 함(S3)

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			now := time.Now().In(configuredLocation) // household.timezone 기준 현재 시간 (§7)

			rulesMap.Range(func(key, value any) bool {
				job := value.(*Job)
				switch job.Type {

				// 1. datetime (1회성) — 창 [at, at+grace], grace 내내 재시도 (S5 B)
				case "datetime":
					at, err := time.ParseInLocation("2006-01-02T15:04:05", job.At, configuredLocation)
					if err != nil {
						return true
					}
					grace := time.Duration(job.GracePeriodMinutes) * time.Minute
					if !now.Before(at) && !now.After(at.Add(grace)) { // at <= now <= at+grace
						tryFire(ctx, rdb, job, at, firedCache)
					}

				// 2. cron (반복) — 창 (lastScan, now], 소급·late-fire 없음 (S3)
				case "cron":
					schedule, err := cronParser.Parse(job.Expression) // github.com/robfig/cron/v3
					if err != nil {
						return true
					}
					occ := schedule.Next(lastScan) // lastScan 이후 첫 발화 (exclusive)
					if !occ.After(now) {           // occ <= now → 창에 듦. 창당 최대 1회(late-fire 방지)
						tryFire(ctx, rdb, job, occ, firedCache)
					}

				// 3. rrule (반복, RFC 5545) — cron과 동형, 창 (lastScan, now]
				case "rrule":
					r, err := rrule.StrToRRule(job.Rrule) // github.com/teambition/rrule-go (DTSTART;TZID 내장)
					if err != nil {
						return true
					}
					occ := r.After(lastScan, false) // exclusive start
					if !occ.IsZero() && !occ.After(now) {
						tryFire(ctx, rdb, job, occ, firedCache)
					}
				}
				return true
			})

			lastScan = now                     // 반복 트리거 창 전진 (PUBLISH 실패해도 전진 — 미발화분은 S3로 영구 스킵)
			cleanExpiredCache(firedCache, now) // 청소 지평 > 최대 grace_period (조기 evict해도 S4/Cooldown 백스톱)
		}
	}
}

// tryFire: PUBLISH 성공(err==nil) 후에만 firedCache를 마킹한다.
// 실패 시 마킹하지 않아 다음 틱이 같은 창에서 재시도한다(S5). triggerChan 같은 중간 디커플링 없이
// 마킹을 발행 결과에 직접 결합해 "마킹됐으나 미발행→영구 유실" 버그를 제거한다.
func tryFire(ctx context.Context, rdb *redis.Client, job *Job, occ time.Time, firedCache map[string]bool) {
	cacheKey := job.RuleID + "@" + occ.UTC().Format(time.RFC3339)
	if firedCache[cacheKey] {
		return
	}
	evt := buildTriggerFiredEvent(job, occ) // TriggerFiredEvent proto 직렬화 (§5)
	if err := rdb.Publish(ctx, "omnihub:event:automation:trigger_fired", evt).Err(); err != nil {
		logger.Error("trigger_fired PUBLISH 실패 — 마킹 보류, 다음 틱 재시도", "rule_id", job.RuleID, "err", err)
		return // firedCache 미마킹 → 같은 창에서 재시도
	}
	firedCache[cacheKey] = true
}
```

---

## 8.1 발화 경계 계약 (DST·윤일·월말) — D23-3 S1

설정 타임존(→ §7·S2)이 DST를 시행하는 지역(예 `America/New_York`)일 때의 경계 거동을 명시 계약으로 고정한다. 기본 `Asia/Seoul`은 DST 미시행이라 해당 없음. **§8 코드가 본 계약의 occurrence-instant 발화 모델을 구현한다(S5에서 정본화 — 권고가 코드로 승격됨).**

- **DST spring-forward (존재하지 않는 시각)**: 봄 전환으로 사라진 벽시계 시각(예 02:00~02:59)에 예약된 트리거는 **그 회차를 건너뛴다(skip)**. roll-forward(다음 유효 시각으로 밀어 발화) 금지. cron·datetime·rrule **전 타입 통일** — 라이브러리별 기본 거동(`Next()`의 roll-forward 등)에 의존하지 않고 skip으로 강제한다. (연 1회 새벽 루틴 누락 < 03:00 몰림 발화의 예측불가, D23-3 결정.)
- **DST fall-back (중복되는 시각)**: 가을 전환으로 두 번 오는 벽시계 시각(예 01:30)은 **발화당 at-most-once**(한 번만). 두 인스턴트는 실제 60분 차이라 벽시계-문자열 dedup으로는 보장 불가 → dedup 키는 **occurrence-instant 기준**이다(§8 `firedCache` 키 = `rule_id@<instant UTC>`라 두 인스턴트를 구분, S5 정본화). 재시작 간 지속성은 **S4** 소관(firedCache는 intra-process best-effort).
- **윤일 2/29**: 리터럴 — 윤년에만 발화(`cron 2/29` 또는 rrule `BYMONTHDAY=29;BYMONTH=2`).
- **월말 31**: 리터럴 — 31일 없는 달(2·4·6·9·11월)은 건너뜀. "매월 말일"이 필요하면 rrule `BYMONTHDAY=-1`을 쓴다(robfig/cron 5필드 표준 파서엔 `L` 미지원).

> **채택(S5):** 발화 판정을 벽시계 분-문자열 매칭 대신 **occurrence 인스턴트가 발화 창에 드는지**로 통일한다(반복=`(lastScan, now]`, datetime=`[at, at+grace]`). 전역 타임스탬프 1개(`lastScan`)·per-rule 상태 불요로 §6.2 무상태 스왑 미덕을 유지하면서 위 계약(특히 DST 양방향)과 PUBLISH 실패 재시도(§9)를 동시에 만족한다.

---

## 9. 에러 처리 & 타임아웃

| 경로 | 타임아웃 | 초과 시 동작 |
|---|---|---|
| 기동 시 GetScheduledRules gRPC | 3초 | 지수 백오프 재시도. 응답 없으면 빈 규칙으로 시작 후 `rules_updated` 대기 |
| **trigger_fired PUBLISH** (Redis 끊김) | 별도 재시도 큐 없음 | **실패 시 `firedCache` 미마킹 → 다음 10초 틱이 같은 발화 창에서 자동 재시도(S5).** 마킹을 PUBLISH 성공에 결합해 "마킹됐으나 미발행→영구 유실" 버그 제거. go-redis 자동 재접속이 transient blip 흡수. 멱등은 하위단(S4 DELETE-게이트·Cooldown·payload dedup) 책임 |

**trigger_fired PUBLISH 실패 거동 (D23-3 S5 확정 — B안):**

| 타입 | Redis 다운이 발화 창을 가로지를 때 | 근거 |
|---|---|---|
| **cron·rrule (반복)** | 창 `(lastScan, now]`은 매 틱 전진 → 분을 넘기면 그 회차 영구 스킵, 다음 회차 정상 재개 | 분 내(≈6틱) blip은 재시도로 흡수. 분 넘김 유실은 S3 no-catch-up과 동일(다운 후 late-fire 몰림 방지가 더 중요) |
| **datetime (1회성)** | 창 `[at, at+grace]`라 **살아있는 동안 grace 내내 재시도** → Redis 복구 즉시 1회 발화 | R15(grace 내 복구)를 프로세스 생애주기와 무관하게 보장. exact-minute만 매칭하면 "Scheduler 살아있는데 grace 내 유실"=R15 위반이라 창으로 확대(S5 B). cold start grace 소급도 이 창의 특수예일 뿐 별도 코드 없음 |

> 비대칭(datetime만 창 확대)은 S3/§9 catch-up 비대칭의 연장이다. cron/rrule에 창을 확대하면 다운 동안 누적된 과거 회차가 복구 시 한꺼번에 발화(S3가 거부한 late-fire 몰림)하므로 채택하지 않는다.

**Scheduler 크래시 복구 — 미발화 보상 정책 (D23-3 S3 확정):**

| 타입 | 다운 중 미발화 시 | 근거 |
|---|---|---|
| **cron·rrule (반복)** | **catch-up 없음** — 놓친 회차는 영구 스킵, 다음 회차부터 정상 재개 | ① 자가치유(다음 회차가 곧 도래) ② 늦은-발화 부작용(다운 3h 후 "오전 루틴"이 10시 발화 등) + 중복발화 회피(`firedCache`는 인메모리라 크래시 시 유실 → catch-up하면 발화 여부 불명·중복 위험; 영속 발화상태 도입은 무상태 설계 §6.2 훼손) |
| **datetime (1회성)** | `grace_period_minutes` 내면 cold start 시 1회 소급, 초과면 영구 소멸 (R15). 사용자가 새 트리거 등록 | 다음 회차가 없어 놓치면 영구 손실 → grace 창이 유일 복구 기회. 발화 후 규칙 제거되므로 재시작 시 `GetScheduledRules` 미반환 → 중복발화 자연 차단(S4) |

> 반복 vs 1회성의 비대칭은 의도된 정본이다. "모든 타입 grace 통일"은 반복 트리거 중복발화 방지를 위해 영속 발화상태가 필요해 채택하지 않는다.

---

## 10. Cold Start 절차

```
Scheduler 기동
  1. Redis 연결 수립 (5초 Ping 타임아웃, 실패 시 즉시 종료)
  1.5 HGET omnihub:state:home:household → timezone으로 configuredLocation 구성 (miss 시 Asia/Seoul, §7)
  2. Redis SUBSCRIBE omnihub:event:automation:rules_updated + omnihub:event:home:household_updated
     (유실 방지를 위해 gRPC 전에 먼저. household_updated 수신 → timezone 재로드·Location 재초기화)
  3. Redis HSET omnihub:sys:services [manifest_json] + PUBLISH omnihub:event:sys:service_manifest "scheduler"
     > ✅ 구현됨 (services/scheduler/main.go — registerManifest)
  4. AgentService.GetScheduledRules gRPC 호출 → 타이머 힙 초기화
  5. 타이머 루프 시작
  6. Liveness heartbeat 고루틴 시작: 5초 주기 SET omnihub:sys:health:scheduler EX 15s
     > ✅ 구현됨 (packages/shared-go/health — StartHeartbeat)

Agent 재시작 감지 (gRPC 연결 끊김):
  → 지수 백오프로 재연결 시도
  → 성공 시 GetScheduledRules 재호출 → 타이머 전체 재초기화

정상 종료 (graceful teardown, 코어 서비스 — Redis 직접 쓰기):
  → DEL omnihub:sys:health:scheduler + HDEL omnihub:sys:services "scheduler"
  → PUBLISH omnihub:event:sys:service_down "scheduler"
  → 하드 크래시 시: sys:health TTL 15s 자동 만료가 liveness 정본, Supervisor reconcile가 잔존 manifest HDEL
    (규격 정본: redis-keys §229·§233 · extension-contract §teardown)
```

> **Liveness (D23-3 S6 반영):** Scheduler는 코어 서비스이므로 `sys:health:scheduler`를 **직접 self-heartbeat**(5s SET·TTL 15s, 확장의 relay 경유 아님)하고 종료 시 DEL한다. 이 heartbeat는 사람 표시용 `/api/health/services`(G6)와 Supervisor manifest reconcile(extension-contract §8)의 liveness 진실원이다 — 게이팅용 아님. heartbeat 5s×3 = TTL 15s 규격은 redis-keys §229 정본을 따른다.

## 11. 로그 레벨·이벤트 태그 정책 (2026-06-25 — ✅ 구현 완료, event 태그 7·debug 강등 0)

> 전역 규약 = `CLAUDE.md` 로깅 규격 · 교차 서비스 비교 = `design/logging.md`. 레벨 floor = `LOG_LEVEL` env(기본 info, `shared-go` 구현 완료). 레벨 분포: info 15·warn 5·error 6·**debug 0**. **firehose 없음 — tick 루프 본문이 이미 무로그**(`runTickerLoop`의 `case <-ticker.C:`에 무조건 info 0개).

**(1) debug 강등** (진짜 firehose 아님 — 규칙 수 종속):

| 메시지 | 위치 | 비고 |
|---|---|---|
| `Registered cron/rrule/datetime trigger` | `rebuildRulesMap` for 루프 | O(N rules) × `rules_updated`·cold-start마다 — N 클 때만 유의미 |

**(2) info 유지** (cold-start·sync 저빈도): `Starting … Scheduler Service` · `Connecting to Redis via UDS`/`Agent Service` · `Fetching initial active rules` · `gRPC Agent Client inactive, skipping initial sync` · `Configured timezone loaded` · `Fetched rules for initial map`/`Rules map successfully rebuilt` · `Received rules_updated event, resyncing` · `Ticker loop initialized`.

**(3) 레벨 불변 + `event` 태그** (마일스톤):

| 메시지 | 레벨 | `event` |
|---|---|---|
| `Trigger fired` | info | `trigger.fired` (firedCache 게이트 = occurrence당 1회, **debug 아님**) |
| `Manifest registered` | info | `service.registered` |
| `household_updated received → timezone reloaded` | info | `schedule.timezone_reloaded` |
| `Redis re-mirror (X2): manifest absent, re-registering` | info | `service.remirror` |
| `Termination signal received, shutting down` | info | `service.shutdown` |
| `CRITICAL: Failed to connect to Redis` | **error** | `service.fatal` |
| `trigger_fired PUBLISH failed — marking deferred` | **error** | `trigger.publish_failed` |

**(4) 일반 warn/error**(실패 경로) 재분류 없음 — UDS fallback·Manifest HSET 실패·rrule 파싱 실패·datetime 파싱 실패·marshal 실패 등 적정.

**서비스 특이**: tick 10초 고정·occurrence-instant 창 모델(§8). `firedCache` 키=`rule@<occurrence UTC>`(mark-after-success). household timezone 구독으로 `loc` 재로드. tick 본문 무로그가 설계적 모범 — 신규 로그도 전이/발화 게이트를 따른다.
