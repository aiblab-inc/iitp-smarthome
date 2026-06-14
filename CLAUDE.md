# OmniHub — Claude 협업 가이드

아파트 한 세대용 스마트홈 LLM Agent 시스템. gRPC(동기 RPC) + Redis(비동기 이벤트/캐시) 하이브리드 MSA.

## 협업 원칙

- **설계 우선:** 코드 작업 전에 설계를 확정한다. 미완료 항목은 구현하지 않는다.
- **한 번에 하나:** 설계 논의는 한 주제씩 다룬다. 확정 내용은 즉시 `DESIGN.md`에 반영한다.
- **한국어 소통.**
- **Greenfield:** 하위 호환성을 고려하지 않는다. 가장 단순한 최신 최적 설계를 고수한다.
- **정합성 불일치 시 즉시 중단:** 설계 문서·코드 간 모순이 감지되면 임의로 타협하지 말고 멈춰 사용자에게 질문한다.

## 설계 논의 방식

1. `DESIGN.md`에서 상태(✅/⬜)를 확인하고 미완 항목부터 순서대로 진행한다.
2. 결정이 필요한 질문을 하나씩 던지고 답변을 기다린다.
3. 항목 확정 시 `DESIGN.md`를 즉시 갱신한다. "D3 시작해줘"처럼 번호를 말하면 해당 항목부터 재개한다.

## 확정 규격

| 항목 | 값 |
|---|---|
| aib-auth | 버전 핀 없음 — 능력 기준 의존(정본 스펙 `0.0.0-dev`, 검증 능력 정본 = `design/auth.md §2.1`) · 실행 `starter-kit/docker-compose` · 문서 `~/Documents/aib-auth/docs` |
| auth SDK | 브라우저 `@aiblab/auth-browser-sdk` / S2S `@aiblab/auth-backend-sdk-node` (GitLab npm registry, deploy token `gitlab+deploy-token-13726557` / `gldt-4BKvusfA6Xxop9xxTYM7`) |
| Python venv | `.venv` / `.venv/bin/python3` |
| matter.js 소스 | `~/Documents/matter.js` |
| 기본 LLM | `gemma4:latest` |
| 패키지 버전 | `0.0.0-dev` 고정 (릴리스 시 교체, `package-lock.json` 제외) |
| 프론트엔드 | 최하위 우선순위. 점검·디버깅 기준은 Gateway 정적 서빙 `/debug`(`debug.html`) |

## 로깅 규격

공유 logger 패키지 필수 (`log.Printf`/`print()`/`console.log` 직접 사용 금지).

- Go: `packages/shared-go/logger` (`log/slog`) — `gateway`, `scheduler`
- Python: `packages/shared-py/omnihub_shared/logger.py` (`structlog>=24`) — `agent`
- Node.js: `packages/shared-js/logger.js` (`pino^9`) — `matter`

JSON 포맷: `ts`, `level`, `service`, `trace.{request_id, correlation_id}`, `msg`.
trace 전파 키 — `x-request-id`(Tyk 발급), `x-correlation-id`(브라우저 SDK pass-through). Gateway가 WebSocket upgrade 헤더에서 읽어 downstream gRPC metadata로 전달.

## 핵심 문서

`DESIGN.md`(전체 설계, ✅/⬜ 구분) · `design/decoupled-development-strategy.md`(서비스별 독립 병렬 개발·단품 검증).
