# OmniHub — Claude 협업 가이드

## 프로젝트 개요

아파트 한 세대를 위한 스마트홈 LLM Agent 시스템.
gRPC over UDS (동기 RPC) + Redis UDS (비동기 이벤트/캐시) 하이브리드 마이크로서비스 아키텍처.

## 핵심 원칙

- **설계 우선:** 코드 작업 전에 설계를 완전히 확정한다. 설계가 미완료된 항목은 구현하지 않는다.
- **질의응답 방식:** 설계 논의는 한 번에 하나의 주제를 다룬다. 여러 주제를 동시에 섞지 않는다.
- **결정 누적:** 확정된 내용은 즉시 `DESIGN.md`에 반영한다.
- **한국어 소통:** 모든 대화는 한국어로 진행한다.

## 핵심 문서

| 파일 | 용도 |
|---|---|
| `DESIGN.md` | 전체 설계 문서. 확정 항목과 미완 항목 구분 표시 |
| `CLAUDE.md` | 이 파일. Claude 협업 방식 정의 |

## 설계 논의 진행 방식

1. 새 설계 주제 시작 전, `DESIGN.md`에서 현재 상태(✅/⬜)를 확인한다.
2. 미완 항목부터 순서대로 진행한다.
3. 각 항목에서 결정이 필요한 질문을 하나씩 던지고 사용자의 답변을 기다린다.
4. 항목이 확정되면 `DESIGN.md`를 즉시 업데이트한다.
5. 사용자가 "D3 시작해줘"처럼 항목 번호를 말하면 해당 항목부터 재개한다.

## 설계 시 지켜야 할 아키텍처 원칙

- **모든 서비스는 동급:** Matter, Weather 등 확장 서비스를 특별 취급하지 않는다. 동일한 manifest 패턴으로 동작한다.
- **단일 책임:** 서비스의 역할이 비대해지면 분리를 검토한다.
- **데이터 소유권 명확화:** 같은 데이터를 두 곳에서 관리하지 않는다.
- **IPC 전용:** 서비스 간 통신은 gRPC over UDS(동기)와 Redis UDS(비동기)만 사용한다. TCP를 쓰면 안 된다.
- **Agent는 추론 엔진:** Agent가 집 프로필(spaces, labels)을 직접 관리하지 않는다. Gateway에서 캐시로 수신한다.

## 코드 작업 시 주의사항

> 현재는 설계 단계. 아래 내용은 구현 시작 후 적용.

**Tradeoff:** These guidelines bias toward caution over speed. For trivial tasks, use judgment.

## 1. Think Before Coding

**Don't assume. Don't hide confusion. Surface tradeoffs.**

Before implementing:
- State your assumptions explicitly. If uncertain, ask.
- If multiple interpretations exist, present them - don't pick silently.
- If a simpler approach exists, say so. Push back when warranted.
- If something is unclear, stop. Name what's confusing. Ask.

## 2. Simplicity First

**Minimum code that solves the problem. Nothing speculative.**

- No features beyond what was asked.
- No abstractions for single-use code.
- No "flexibility" or "configurability" that wasn't requested.
- No error handling for impossible scenarios.
- If you write 200 lines and it could be 50, rewrite it.

Ask yourself: "Would a senior engineer say this is overcomplicated?" If yes, simplify.

## 3. Surgical Changes

**Touch only what you must. Clean up only your own mess.**

When editing existing code:
- Don't "improve" adjacent code, comments, or formatting.
- Don't refactor things that aren't broken.
- Match existing style, even if you'd do it differently.
- If you notice unrelated dead code, mention it - don't delete it.

When your changes create orphans:
- Remove imports/variables/functions that YOUR changes made unused.
- Don't remove pre-existing dead code unless asked.

The test: Every changed line should trace directly to the user's request.

## 4. Goal-Driven Execution

**Define success criteria. Loop until verified.**

Transform tasks into verifiable goals:
- "Add validation" → "Write tests for invalid inputs, then make them pass"
- "Fix the bug" → "Write a test that reproduces it, then make it pass"
- "Refactor X" → "Ensure tests pass before and after"

For multi-step tasks, state a brief plan:
```
1. [Step] → verify: [check]
2. [Step] → verify: [check]
3. [Step] → verify: [check]
```

Strong success criteria let you loop independently. Weak criteria ("make it work") require constant clarification.

---

**These guidelines are working if:** fewer unnecessary changes in diffs, fewer rewrites due to overcomplication, and clarifying questions come before implementation rather than after mistakes.

---

## 버전 정책 (확정)

개발 소스의 모든 패키지 버전은 `0.0.0-dev`로 고정한다. 릴리스 시에만 실제 버전으로 교체한다.

대상 파일: `pyproject.toml`, `package.json` (자동 생성 파일인 `package-lock.json` 제외)

## 로깅 규격 (확정)

모든 서비스는 공유 logger 패키지를 사용한다. `log.Printf` / `print()` / `console.log` 직접 사용 금지.

### JSON 출력 포맷

```json
{
  "ts":      "2026-05-30T12:00:00.000Z",
  "level":   "INFO",
  "service": "<서비스명>",
  "trace": {
    "request_id":     "Tyk 발급 구간 ID (WebSocket upgrade 헤더 x-request-id)",
    "correlation_id": "브라우저 SDK 세션 ID (x-correlation-id, pass-through)"
  },
  "msg": "로그 메시지"
}
```

### 공유 패키지 위치

| 언어 | 패키지 | 라이브러리 |
|---|---|---|
| Go | `packages/shared-go/logger/` | `log/slog` (stdlib) |
| Python | `packages/shared-py/omnihub_shared/logger.py` | `structlog>=24.0` |
| Node.js | `packages/shared-js/logger.js` | `pino^9` |

### 언어별 사용 패턴

**Go** (`gateway`, `scheduler`):
```go
import "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/shared-go/logger"

log := logger.New("gateway")                              // 서비스 시작 시
log = logger.WithTrace(log, requestID, correlationID)     // 요청 수신 시
log.Info("WebSocket connected", "addr", r.RemoteAddr)
```

**Python** (`agent`):
```python
from omnihub_shared.logger import configure, get_logger, bind_trace, clear_trace

configure()                          # serve() 최상단에서 1회
log = get_logger("agent")

# gRPC 핸들러 시작/종료
bind_trace(req_id, correlation_id)
log.info("Chat started")
clear_trace()                        # 핸들러 종료 시 (스레드 재사용 오염 방지)
```

**Node.js** (`matter`):
```javascript
const { createLogger, withTrace } = require('../../packages/shared-js/logger');

const log = createLogger('matter');
const reqLog = withTrace(log, requestId, correlationId);  // gRPC 핸들러 시작 시
reqLog.info('Command received');
```

### gRPC Metadata 전파 키

Gateway가 WebSocket upgrade 헤더에서 읽어 downstream gRPC 호출에 실어 보낸다.

| gRPC metadata 키 | 출처 |
|---|---|
| `x-request-id` | `X-Request-Id` HTTP 헤더 (Tyk 발급) |
| `x-correlation-id` | `X-Correlation-Id` HTTP 헤더 (브라우저 SDK, pass-through) |

