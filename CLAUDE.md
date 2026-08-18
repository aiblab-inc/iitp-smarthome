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
| aib-auth | 버전 핀 없음 — 능력 기준 의존(정본 스펙 `0.0.0-dev`, 검증 능력 정본 = `design/auth.md §2.1`) · 실행 = 루트 `docker-compose.yml`(auth-server+tyk 서비스, 설정 정본 `deploy/auth/{keys,config}`·`deploy/tyk/{tyk.conf,policies}`·`deploy/tyk-apps`) · 문서 `~/Documents/aib-auth/docs` |
| auth SDK | 브라우저 `@aiblab/auth-browser-sdk` / S2S `@aiblab/auth-backend-sdk-node` (GitLab npm registry, deploy token `gitlab+deploy-token-13726557` / `gldt-4BKvusfA6Xxop9xxTYM7`). **v0.17.0 정합(2026-07-04)**: 로그인 식별자 = **username**(불변, email 로그인 폐지 — email 은 연락·복구용) · refresh token = **httpOnly 쿠키**(body/localStorage 폐지, 부팅 복원 = SDK `restoreSession()`) · 운영 핀 = compose auth-server v0.17.0·web SDK ^0.17.0 · 정본 = `design/auth.md §2.10`. 관리자 세대원 신원 편집(name·email)·위임 PIN 초기화 = Browser SDK `admin.updateUserName`/`updateUserEmail`/`resetUserPin`·`getUserPinStatus` (aib-auth **v0.16.0**+, /admin/users/{id}/{name,email,pin}). PIN 은 초기화(DELETE)만 — 값 설정은 본인 `setPin`. username 은 편집 불가(가입 시 확정). |
| Python venv | `.venv` / `.venv/bin/python3` |
| matter.js 소스 | `~/Documents/matter.js` |
| 기본 LLM | `qwen/qwen3.5-9b`(LM Studio 서빙, `host.docker.internal:1234/v1` — 2026-07-17 Ollama→LM Studio 전환, 동일 qwen3.5 9B MLX) + 프롬프트 정적부 `LLM_PROMPT_LANG=en` + `LLM_REASONING_EFFORT=none`(하이브리드 thinking 오프 — 재검증 = 표준 3발화 1런 + 난이도 사다리 3런: 판정 축 전건 유지·라운드 평균 지연 3~4×↓. 제어는 `reasoning_effort` 파라미터만 유효, `chat_template_kwargs`·`/no_think` 무동작 실측). env 오버라이드 가능 · 모델 채택 근거 = 2026-07-05 벤치 3종(`design/plan-agent-prompt-tuning.md` §P12) · 백엔드 전환·thinking 오프 정본 = 같은 문서 **§P14**. ⚠️ qwen 은 ko 프롬프트에서 사다리 L5 능력경계 우회 실측 — en 세트 유지 |
| 패키지 버전 | `0.0.0-dev` 고정 (릴리스 시 교체, `package-lock.json` 제외) |
| 프론트엔드 | 정본 = `frontend/web`(React Router SPA) + `frontend/wallpad`·`frontend/mobile` + 공유 `packages/ui`(워크스페이스). 점검·디버깅 기준 = 운영 SPA + 공유 logger 구조화 로그(구 Gateway `/debug`·`debug.html` WS 콘솔은 2026-06-29 제거 — innerHTML XSS 표면). 구 `services/frontend`는 제거됨 |
| ext-tools Kakao | 라이브 운영 전제(운영자 제공): `KAKAO_REST_API_KEY`(카카오 developers REST 키, `.env`·미커밋) + 세대 주소(`PUT /api/household` → `state:home:household.address`). 부재 시 코드·단위검증만, 라이브 E2E 이연 |

## 새 워크트리 부트스트랩

생성 코드(`*.pb.go`·`*_pb2.py`)와 시크릿은 git 미추적이라 `git worktree` 체크아웃은 **빈 상태로 출발**한다. 새 워크트리에서 처음 작업할 때 순서대로:

1. `cp <메인 체크아웃>/.env .env` · `cp <메인 체크아웃>/.npmrc .npmrc` — 미커밋 시크릿(`KAKAO_REST_API_KEY`·S2S·GitLab npm deploy token). 누락 시 각각 geocode 무동작 · `docker compose build`(web) 실패.
2. JWT 서명 키쌍(`deploy/auth/keys/*.pem`)은 **복사 불요** — 부재 시 auth-server 가 자동 생성하고, Tyk 의 검증 공개키(`jwt_source`)는 `tyk-apps-render` 가 그 `public.pem` 에서 매 기동 렌더한다(아래 §). 다른 스택과 세션을 공유하려는 경우에만 키를 복사한다(교체 시 기존 토큰 무효 → **재로그인**).
3. `uv sync` — Python 워크스페이스 + `grpcio-tools`(`.venv` 는 워크트리에 상속되지 않는다).
4. `./generate.sh` — Go `*.pb.go`(빌드·`go test` 필수) + Python `*_pb2.py`(pytest·IDE용).
5. `docker compose up -d --build`.

**Docker 이미지는 호스트 생성물에 비의존**이다 — Python 이미지(agent·ext-tools·messenger·extensions/kma)는 각자 `protogen` 스테이지가 `packages/proto` 에서 스텁을 직접 생성한다. 4번을 건너뛰어도 이미지는 정합하며, 과거처럼 "빌드 성공 → 런타임 `ImportError` 크래시 루프"가 재발하지 않는다. Go 는 스텁 부재 시 빌드 단계에서 즉시 실패한다(무증상 없음). matter(Node)는 `.proto` 원본을 런타임 로드하므로 생성 대상이 아니다.

**Tyk 앱 정의는 렌더 산출물이다** — `deploy/tyk-apps/` 는 **템플릿**이고, `tyk-apps-render`(일회성 컨테이너)가 `omnihub-gateway.json.tmpl` 의 `@FROM_PUBLIC_PEM@` 를 `deploy/auth/keys/public.pem` 의 base64 로 치환해 명명 볼륨 `tyk-apps` 에 쓴다. Tyk 는 그 볼륨만 읽는다. 과거엔 공개키가 앱 정의에 **커밋**돼 있고 짝인 `*.pem` 은 미커밋이라, 새 환경에서 키가 자동 생성되면 서명/검증이 어긋나 전 API 가 Tyk 단계에서 `403 Key not authorized`(gateway 로그 무흔적)로 죽었다(2026-08-18 실사고). 이제 그 불일치 상태 자체가 표현 불가능하다.

- **수정 지점 = 템플릿**. 볼륨의 렌더 산출물(`_generated` 필드로 표시)을 고치면 다음 렌더에 덮어써진다.
- **반영 = 2단계**(실측): `docker compose up -d`(렌더 재실행 — 일회성 컨테이너는 `restart` 로 재실행되지 않는다) **+** `docker compose restart tyk`(뜬 상태의 Tyk 는 `up -d` 로 재기동되지 않아 메모리의 옛 스펙을 그대로 쓴다).
- 전제 = Tyk·auth-server 가 같은 호스트에서 키 디렉터리를 공유. 다중 호스트 배포는 JWKS 가 정답이나 aib-auth 미제공(2026-08-18 확인).

## 로깅 규격

공유 logger 패키지 필수 (`log.Printf`/`print()`/`console.log` 직접 사용 금지).

- Go: `packages/shared-go/logger` (`log/slog`) — `gateway`, `scheduler`, `supervisor`, `relay`
- Python: `packages/shared-py/omnihub_shared/logger.py` (`structlog>=24`) — `agent`, `ext-tools`, `messenger`
- Node.js: `packages/shared-js/logger.js` (`pino^9`) — `matter`

JSON 포맷: `ts`, `level`, `service`, `trace.{request_id, correlation_id}`, `msg`.
trace 전파 키 — `x-request-id`(Tyk가 매 요청 발급), `x-correlation-id`(있으면 Tyk pass-through, **없으면 백엔드가 request_id로 폴백**). 브라우저 SDK는 correlation을 기본 미주입하고 `withTransaction()` 묶음에만 발급하므로(aib-auth v0.11.0), 평시 web/WS 경로의 correlation은 사실상 request_id다. Gateway가 ingress 헤더에서 읽어 downstream gRPC metadata로 전달.

레벨 = `info`/`warn`/`error`(+ `debug`) — **NOTICE 레벨 미도입**(3-언어 enum 단순성 보존). "운영 중요도"는 레벨이 아니라 **선택 필드로 표현**한다(중요도 ⊥ 심각도):

- **`event`** (`<도메인>.<동사>`, 예 `device.commissioned`·`member.deleted`): 상태변경 마일스톤 태그. 레벨과 직교 — `info`뿐 아니라 `error`에도 병용(`device.commission_failed`). 운영 서사·감사·알람은 **`event`로 질의**(`msg` 산문 문자열 매칭 금지 — 문구 변경에 깨짐). 이름은 서비스별 큐레이트(정본 = 각 서비스 설계 문서).
- **`src`**: 외부 라이브러리 로그를 공유 logger로 **브리지**할 때 출처 태그(예 `src:"matter.js"` + `facility`). 외부 라이브러리(matter.js 등)는 자체 로거를 공유 logger로 브리지해 **단일 JSON 스트림**에 합치고, 레벨 floor는 env로 제어한다(matter.js `NOTICE→info` 매핑; 정본 = `svc-matter.md` 로그 레벨·이벤트 태그 정책).

floor = env **`LOG_LEVEL`**(`debug`/`info`/`warn`/`error`, 기본 `info`) — 3개 공유 로거 공통. matter.js 라이브러리 floor는 별도 `MATTER_LOG_LEVEL`. 교차 서비스 분석·`event` 통합 taxonomy·`LOG_LEVEL` 설계 정본 = `design/logging.md`.

## 핵심 문서

`DESIGN.md`(전체 설계, ✅/⬜ 구분) · `design/decoupled-development-strategy.md`(서비스별 독립 병렬 개발·단품 검증).
