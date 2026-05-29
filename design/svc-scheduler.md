# Scheduler 서비스 설계

> 최종 업데이트: 2026-05-26  
> 기술 스택: Python · croniter · python-dateutil · redis · grpcio · asyncio · pytz  
> 관련 문서: [ipc-contracts.md](ipc-contracts.md), [extension-contract.md](extension-contract.md)

---

## 1. 역할과 존재 이유

자동화 트리거는 성격에 따라 처리 위치가 나뉜다.

| 트리거 종류 | 처리 위치 | 이유 |
|---|---|---|
| `attribute_changed`, `weather` (반응형) | Agent 내부 AutomationEngine | Agent가 이미 수신 중인 Redis 이벤트를 직접 활용 |
| `cron`, `datetime` (시간 기반) | **Scheduler Service (별도 프로세스)** | 타이머 루프와 rrule 계산을 Agent 이벤트 루프 밖으로 격리 |

Scheduler는 Agent 내부 데이터를 소비하는 라우팅 레이어가 아니라, **시간 이벤트를 생산하는 독립 외부 서비스**다.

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
| `cron` | `{ "type": "cron", "expression": "0 18 * * 1-5" }` | `croniter`로 파싱, 반복 발화 |
| `datetime` | `{ "type": "datetime", "at": "2026-06-01T08:00:00" }` | 1회 발화 후 제거 |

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

## 6. 규칙 동기화 흐름

Scheduler는 Agent SQLite에 직접 접근하지 않는다. 모든 규칙 정보는 gRPC/Redis를 통해 수신한다.

### 6.1 초기 로딩 (서비스 기동 시)

```
Scheduler 기동
  → AgentService.GetScheduledRules gRPC 호출 (agent-grpc.sock, 타임아웃 3초)
  → ScheduledRulesResponse.rules[] 수신
  → cron/datetime 규칙만 필터링하여 타이머 힙 초기화

datetime 과거 트리거 필터링:
  at < now 인 경우 등록하지 않고 건너뜀 (소급 실행 방지)
```

```python
def load_rules(rules: list[dict], tz) -> None:
    now = datetime.now(tz=tz)
    for rule in rules:
        for trigger in json.loads(rule.trigger_events):
            if trigger["type"] == "cron":
                next_fire = croniter(trigger["expression"], now).get_next(datetime)
                heapq.heappush(scheduled_jobs, (next_fire, Job(rule, trigger)))
            elif trigger["type"] == "datetime":
                fire_at = parse_datetime(trigger["at"], tz)
                if fire_at <= now:
                    logger.warning("rule %s datetime trigger is in the past, skipping",
                                   rule.rule_id)
                    continue
                heapq.heappush(scheduled_jobs, (fire_at, Job(rule, trigger)))
```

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
  timezone: "Asia/Seoul"   # pytz.timezone()으로 로드
```

- `cron` 표현식: `croniter(expression, now)` — `now = datetime.now(tz=configured_tz)` 주입
- `datetime.at` 필드: offset 없는 값은 configured_tz 기준으로 해석
- 서버 timezone 변경 시에도 Scheduler 동작에 영향 없음

---

## 8. 타이머 루프 구조

```python
import heapq, pytz
from datetime import datetime

async def timer_loop():
    tz = pytz.timezone(config.scheduler.timezone)

    while True:
        if not scheduled_jobs:
            await asyncio.sleep(60)
            continue

        now = datetime.now(tz=tz)
        fire_at, job = scheduled_jobs[0]  # 최소 힙: 가장 빠른 발화
        wait = (fire_at - now).total_seconds()

        if wait > 0:
            await asyncio.sleep(min(wait, 60))  # 최대 60초 단위로 sleep
            continue

        heapq.heappop(scheduled_jobs)
        await publish_trigger_fired(job)

        if job.type == "cron":
            next_fire = croniter(job.expression, now).get_next(datetime)
            heapq.heappush(scheduled_jobs, (next_fire, job))
        # datetime 타입: 1회 발화 후 힙에서 제거 (소급 실행 없음)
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
