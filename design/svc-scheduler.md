# Scheduler 서비스 설계

> 최종 업데이트: 2026-06-01  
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
| 발행 | Redis PUBLISH | `omnihub:event:scheduler:trigger_fired` |
| 구독 | Redis SUBSCRIBE | `omnihub:event:agent:rules_updated` |
| 초기화 | gRPC 클라이언트 | `AgentService.GetScheduledRules` 동기 호출 |

---

## 3. Service Manifest 등록

서비스 기동 시 Redis에 manifest를 등록한다. 상세 규칙은 [extension-contract.md](extension-contract.md) 참조.

```json
{
  "name": "scheduler",
  "version": "1.0.0",
  "tools": [],
  "events": ["omnihub:event:scheduler:trigger_fired"],
  "context_contributions": {},
  "logging": { "enabled": false }
}
```

---

## 4. 지원 트리거 유형

| type | 예시 | 비고 |
|---|---|---|
| `cron` | `{ "type": "cron", "expression": "0 18 * * 1-5" }` | Go 네이티브 `robfig/cron` v3 라이브러리로 파싱, 반복 발화 |
| `datetime` | `{ "type": "datetime", "at": "2026-06-01T08:00:00", "grace_period_minutes": 15 }` | 1회 발화 후 제거. 스케줄러 재시작 시 유예 시간 내 소급 가능 |

그 외 타입(`attribute_changed`, `weather`, `presence`, `extension_event`)은 Agent 내부 AutomationEngine이 처리한다. Scheduler는 무시한다.

---

## 5. trigger_fired 이벤트 규약

타이머 발화 시 Redis `omnihub:event:scheduler:trigger_fired`로 `TriggerFiredEvent` proto를 직렬화하여 발행한다.

| 필드 | 타입 | 설명 |
|---|---|---|
| `rule_id` | string | 발화 대상 자동화 규칙 ID |
| `triggered_by` | string | `"cron"` \| `"datetime"` |
| `expression` | string | cron 표현식 (cron 타입만) |
| `at` | string | 예약 시각 ISO 8601 (datetime 타입만) |
| `fired_at` | string | 실제 발화 시각 ISO 8601 |

**Agent의 수신 처리 (Graceful ignore):**
```
trigger_fired 수신 → rule_id로 automation_rules SQLite 조회
  → 미존재: 경고 로그 후 종료 (삭제된 규칙 소급 실행 없음)
  → 존재: automation_graph 실행
```

---

## 6. 스케줄러 라이프사이클 및 실시간 동기화

### 6.1 Cold Start 시 타이머 힙 빌드 및 과거 예약 소급 처리
Scheduler 기동 시 `AgentService.GetScheduledRules` gRPC 인터페이스를 호출해 최신 규칙 목록을 일괄 가져온 후 다음과 같이 Go 네이티브 힙을 생성합니다.

1. **cron 트리거**: `github.com/robfig/cron/v3` 파서를 이용하여 설정된 시간대(`config.yaml`) 기준의 최초 발화 시각을 계산하여 최소 힙에 추가합니다.
2. **datetime 트리거 (Grace Period 적용)**:
   * 예약 시각(`at`)이 현재 시각 이전(`at < now`)이더라도, 예약에 지정된 `grace_period_minutes` 내에 존재한다면(즉, `at + grace_period_minutes >= now`), 유효한 소급 예약으로 판단하여 1회 소급 발화시킵니다.
   * `grace_period_minutes` 설정이 없거나, 유예 시간을 초과한 과거의 단발성 예약은 힙에 등록하지 않고 무시 및 경고 로그 처리합니다.

### 6.2 실시간 갱신 (규칙 CRUD 시)

```
Agent가 automation_rule CRUD 완료
  → Redis PUBLISH omnihub:event:agent:rules_updated
  → RulesUpdatedEvent { rules: [...전체 목록...] }

Scheduler (SUBSCRIBE)
  → 수신 → 기존 타이머 전체 클리어 → 새 규칙 목록으로 전체 재등록
```

delta 계산 없이 전체 교체한다.

---

## 7. Timezone 설정

모든 cron/datetime 트리거의 기준 시간대를 `config.yaml`에 명시한다. 서버 localtime에 의존하지 않는다 (R10).

```yaml
# services/scheduler/config.yaml
scheduler:
  timezone: "Asia/Seoul"
```

- `cron` 표현식: `robfig/cron` v3 표준 스펙 준수 (5필드 또는 옵션에 따라 초 단위 지원). 파싱 시 설정된 시간대(`configured_tz`)를 주입하여 동작.
- `datetime.at` 필드: offset이 없는 값은 `configured_tz` 기준으로 로컬 타임 해석.
- 서버 timezone 변경 시에도 Scheduler 동작에 영향 없음

---

## 8. 타이머 루프 구조 (Go Implementation)

Go의 **`container/heap`** 인터페이스와 **`time.Timer`**를 활용하여 초정밀 고성능 타이머 루프를 구동한다. 

```go
package main

import (
	"container/heap"
	"time"
)

type Job struct {
	RuleID      string    `json:"rule_id"`
	Type        string    `json:"type"`
	Expression  string    `json:"expression"`
	NextFireAt  time.Time `json:"next_fire_at"`
}

// container/heap을 위한 PriorityQueue 구현 (최소 힙)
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

func TimerLoop(pq *PriorityQueue, triggerChan chan<- *Job) {
	for {
		if pq.Len() == 0 {
			time.Sleep(1 * time.Second)
			continue
		}

		now := time.Now()
		nextJob := (*pq)[0] // 최소 힙의 최상단 (가장 빠른 발화)
		duration := nextJob.NextFireAt.Sub(now)

		if duration > 0 {
			// 다음 발화 시각까지 Timer 대기 (실시간 중단/갱신 채널과 select 결합 권장)
			timer := time.NewTimer(duration)
			<-timer.C
			continue
		}

		// 시간 도래: 힙에서 꺼내어 발화 이벤트 전송
		job := heap.Pop(pq).(*Job)
		triggerChan <- job

		if job.Type == "cron" {
			// Go 네이티브 robfig/cron 라이브러리를 사용해 '다음 발화 시각' 계산 후 힙에 재등록
			nextFire := calculateNextCronTime(job)
			job.NextFireAt = nextFire
			heap.Push(pq, job)
		}
		// datetime 일회성 규칙은 재등록 없이 소멸
	}
}
```

---

## 9. 에러 처리 & 타임아웃

| 경로 | 타임아웃 | 초과 시 동작 |
|---|---|---|
| 기동 시 GetScheduledRules gRPC | 3초 | 지수 백오프 재시도. 응답 없으면 빈 규칙으로 시작 후 `rules_updated` 대기 |

**Scheduler 크래시 복구:**
- cron 트리거: 크래시 중 발화 시각은 건너뜀. 다음 주기에 정상 발화 재개.
- datetime 트리거: 단발성이므로 유실 시 영구 소멸 (예상된 동작 — R15). 사용자가 새 datetime 트리거를 등록해야 한다.

---

## 10. Cold Start 절차

```
Scheduler 기동
  1. Redis 연결 수립 (exponential backoff, 최대 30초)
  2. Redis SUBSCRIBE omnihub:event:agent:rules_updated (유실 방지를 위해 gRPC 전에 먼저)
  3. Redis HSET omnihub:services [manifest_json] + PUBLISH omnihub:event:service:manifest "scheduler"
  4. AgentService.GetScheduledRules gRPC 호출 → 타이머 힙 초기화
  5. 타이머 루프 시작

Agent 재시작 감지 (gRPC 연결 끊김):
  → 지수 백오프로 재연결 시도
  → 성공 시 GetScheduledRules 재호출 → 타이머 전체 재초기화
```
