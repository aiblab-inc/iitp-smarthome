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
| 발행 | Redis PUBLISH | `omnihub:event:automation:trigger_fired` |
| 구독 | Redis SUBSCRIBE | `omnihub:event:automation:rules_updated` |
| 초기화 | gRPC 클라이언트 | `AgentService.GetScheduledRules` 동기 호출 |

---

## 3. Service Manifest 등록

서비스 기동 시 Redis에 manifest를 등록한다. 상세 규칙은 [extension-contract.md](extension-contract.md) 참조.

```json
{
  "name": "scheduler",
  "version": "1.0.0",
  "tools": [],
  "events": ["omnihub:event:automation:trigger_fired"],
  "context_contributions": {}
}
```

---

## 4. 지원 트리거 유형

| type | 예시 | 비고 |
|---|---|---|
| `cron` | `{ "type": "cron", "expression": "0 18 * * 1-5" }` | Go 네이티브 `robfig/cron` v3 라이브러리로 파싱, 반복 발화 |
| `datetime` | `{ "type": "datetime", "at": "2026-06-01T08:00:00", "grace_period_minutes": 15 }` | 1회 발화 후 제거. 스케줄러 재시작 시 유예 시간 내 소급 가능 |
| `rrule` | `{ "type": "rrule", "rrule": "DTSTART;TZID=Asia/Seoul:20260601T080000\nRRULE:FREQ=WEEKLY;BYDAY=MO,WE,FR" }` | RFC 5545 iCal 문자열. `github.com/teambition/rrule-go` 라이브러리로 파싱, 반복 발화 |

그 외 타입(`attribute_changed`, `weather`, `presence`, `extension_event`)은 Agent 내부 AutomationEngine이 처리한다. Scheduler는 무시한다.

---

## 5. trigger_fired 이벤트 규약

타이머 발화 시 Redis `omnihub:event:automation:trigger_fired`로 `TriggerFiredEvent` proto를 직렬화하여 발행한다.

| 필드 | 타입 | 설명 |
|---|---|---|
| `rule_id` | string | 발화 대상 자동화 규칙 ID |
| `triggered_by` | string | `"cron"` \| `"datetime"` \| `"rrule"` |
| `expression` | string | cron 표현식 (cron 타입만) |
| `at` | string | 예약 시각 ISO 8601 (datetime 타입만) |
| `fired_at` | string | 실제 발화 시각 ISO 8601 |

> **참고:** `events.proto`의 `TriggerFiredEvent.triggered_by` 필드 주석에는 현재 `"cron" | "datetime"`만 열거되어 있으나, `"rrule"`도 유효한 값이다. 해당 주석은 추후 업데이트가 필요하다.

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

1. **cron 트리거**: 규칙을 인메모리 맵에 등록하고 10초 주기 스캔 루프에서 `robfig/cron/v3` 파서를 기반으로 해당 분(Minute)의 정합성을 매칭합니다.
2. **datetime 트리거 (Grace Period 적용)**:
   * 예약 시각(`at`)이 현재 시각 이전(`at < now`)이더라도, 지정된 `grace_period_minutes` 유예 시간 범위 내에 존재한다면(즉, `at + grace_period_minutes >= now`), 유효한 소급 예약으로 판단하여 기동 즉시 1회 소급 발화 이벤트를 발행합니다.
   * 유예 시간을 초과한 과거의 일회성 예약은 복구 대상에서 완전히 무시하고 스킵합니다.

### 6.2 실시간 갱신 (규칙 CRUD 시)

```
Agent가 automation_rule CRUD 완료
  → Redis PUBLISH omnihub:event:automation:rules_updated
  → RulesUpdatedEvent { rules: [...전체 목록...] }

Scheduler (SUBSCRIBE)
  → 수신 → 인메모리 규칙 맵 전체 Clear 후 1회 동적 교체(Swap)
```

delta 계산이나 복잡한 동시성 인터럽트(Timer Stop) 없이 규칙 맵 전체를 즉시 간결하게 원자적으로 스왑합니다.

---

## 7. Timezone 설정

모든 cron/datetime/rrule 트리거의 기준 시간대는 환경 변수 `TZ`로 지정한다. 서버 localtime에 의존하지 않는다.

- `TZ` 환경 변수가 설정되어 있으면 해당 값을 사용한다.
- `TZ`가 설정되지 않은 경우 `"Asia/Seoul"`을 하드코딩 기본값으로 사용한다.
- `config.yaml`은 사용하지 않는다.

```
TZ=America/New_York  # 예시: 서울 외 지역 배포 시
```

- `cron` 표현식: `robfig/cron` v3 표준 스펙 준수 (5필드 또는 옵션에 따라 초 단위 지원). 파싱 시 설정된 시간대(`configured_tz`)를 주입하여 동작.
- `datetime.at` 필드: offset이 없는 값은 `configured_tz` 기준으로 로컬 타임 해석.
- 서버 timezone 변경 시에도 Scheduler 동작에 영향 없음 (`TZ` 환경 변수로 제어)

---

## 8. 타이머 루프 구조 (Go Ticker Implementation)

동적 힙 스왑 및 복잡한 고루틴 인터럽트 처리를 완전히 생략하고 안정성을 보장하기 위해, **10초 주기로 메모리 맵 전체를 스캔하여 분 단위로 정밀 발화하는 인메모리 틱 폴링(Tick Polling)** 구조를 구현한다.

```go
package main

import (
	"context"
	"sync"
	"time"
)

type Job struct {
	RuleID     string `json:"rule_id"`
	Type       string `json:"type"`      // "cron" | "datetime"
	Expression string `json:"expression"` // cron type
	At         string `json:"at"`         // datetime type ISO8601
}

// 10초마다 깨어나서 현재 분(Minute) 시각에 발화할 예약 규칙이 인메모리 맵에 있는지 스캔
func TickerLoop(ctx context.Context, rulesMap *sync.Map, triggerChan chan<- *Job) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()

	// 중복 발화 방지용 캐시 (동일 Minute 내에 동일 RuleID가 중복 실행되는 것을 완전 차단)
	// key: "rule_id:YYYY-MM-DDThh:mm"
	firedCache := make(map[string]bool)

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			now := time.Now().In(configuredLocation) // config.yaml에 명시된 타임존 기준 현재 시간
			currentMinuteStr := now.Format("15:04")   // "14:30" 등 시분 매핑

			rulesMap.Range(func(key, value any) bool {
				job := value.(*Job)
				
				// 1. datetime (단발성) 규칙 처리
				if job.Type == "datetime" {
					jobTime, err := time.ParseInLocation("2006-01-02T15:04:05", job.At, configuredLocation)
					if err == nil {
						// 분 단위 정합성 확인
						if jobTime.Format("2006-01-02T15:04") == now.Format("2006-01-02T15:04") {
							cacheKey := job.RuleID + ":" + now.Format("2006-01-02T15:04")
							if !firedCache[cacheKey] {
								firedCache[cacheKey] = true
								triggerChan <- job
							}
						}
					}
				}

				// 2. cron (반복성) 규칙 처리
				if job.Type == "cron" {
					// github.com/robfig/cron/v3 표준 파서 사용
					schedule, err := cronParser.Parse(job.Expression)
					if err == nil {
						// 10초 틱 안에서 cron의 다음 발화 예정 시간이 현재 분(Minute)과 일치하는지 가볍게 계산
						// robfig/cron의 Next(now-1min)는 현재 시점 이후의 가장 빠른 발화 시각을 반환
						nextTime := schedule.Next(now.Add(-1 * time.Minute))
						if nextTime.Format("2006-01-02T15:04") == now.Format("2006-01-02T15:04") {
							cacheKey := job.RuleID + ":" + now.Format("2006-01-02T15:04")
							if !firedCache[cacheKey] {
								firedCache[cacheKey] = true
								triggerChan <- job
							}
						}
					}
				}
				return true
			})

			// 오래된 중복 발화 방지 캐시 수시 청소 (메모리 누수 방지, 지난 5분 이전 캐시 제거)
			cleanExpiredCache(firedCache, now)
		}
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
  1. Redis 연결 수립 (5초 Ping 타임아웃, 실패 시 즉시 종료)
  2. Redis SUBSCRIBE omnihub:event:automation:rules_updated (유실 방지를 위해 gRPC 전에 먼저)
  3. Redis HSET omnihub:sys:services [manifest_json] + PUBLISH omnihub:event:sys:service_manifest "scheduler"
     > ⚠️ 구현 현황: 미구현
  4. AgentService.GetScheduledRules gRPC 호출 → 타이머 힙 초기화
  5. 타이머 루프 시작

Agent 재시작 감지 (gRPC 연결 끊김):
  → 지수 백오프로 재연결 시도
  → 성공 시 GetScheduledRules 재호출 → 타이머 전체 재초기화
```
