# 제어 + 대화 이력 E2E 드라이버 (agent Chat 경유)

발화 → `AgentService.Chat`(gRPC) → (Fast-Path 미스 → LLM) → `control_device` → `MatterService` → matter-sim
경로를 **실제 agent로** 구동하고, `state:device:attr` Redis 캐시로 기기 상태 변화를 검증한다.
`control_cl.py`에 추가한 명령(Thermostat setpoint·mode, WindowCovering 위치) 중 sim이 검증 가능한 것을 다룬다.
이어서 그 발화들이 checkpoints 에 쌓인 것을 **대화 이력(D29)** 조회 RPC로 되짚어 검증한다(아래 §대화 이력).

## 전제

- 스택 기동 + **host LM Studio**(agent `LLM_BASE_URL=host.docker.internal:1234`, 기본 `qwen/qwen3.5-9b` · `LLM_REASONING_EFFORT=none` — 2026-07-17 Ollama→LM Studio 전환, `plan-agent-prompt-tuning.md` §P14).
- **커미셔닝은 home-seed에 위임** — 드라이버 실행 전에 반드시 선행.

## 실행

```bash
# 1) 스택 기동 (agent 포함 — LLM 필요)
docker compose up -d

# 2) 커미셔닝 (home-seed P8 — sim 기기 → gateway 커미셔닝→배정, 멱등)
docker compose --profile seed run --rm home-seed

# 3) 제어 E2E 드라이버
docker compose --profile e2e run --rm e2e-control
```

종료 코드: `0`=전건 PASS, `1`=일부 FAIL, `2`=기기 미커미셔닝(home-seed 선행 필요).

## 검증 방식

각 시나리오마다: baseline 읽기 → 발화 전송 → `matter GetNodeState`(전 스칼라 attribute 능동-read)로
Redis 캐시를 강제 갱신 → `omnihub:state:device:attr:{node}:{ep}`의 `cl:{cl}:{attr}` 필드를 목표값±허용오차로
폴링(≤`E2E_POLL_TIMEOUT`, 기본 30s). LLM이 다른 tool/값을 고르면 FAIL로 **실제값을 함께** 보고한다
(경로 자체는 실제 agent이므로 회귀·NLU 문제를 동시에 드러낸다).

## 시나리오 (sim 초기값과 다른 목표 → 변화 감지)

| 발화 | 기대 attribute | 목표 | sim 초기값 |
|---|---|---|---|
| 안방 에어컨을 27도로 설정해줘 | `cl:513:occupiedCoolingSetpoint` | 2700 | 2600 |
| 안방 에어컨을 냉방 모드로 바꿔줘 | `cl:513:systemMode` | 3 (Cool) | 0 (Off) |
| 안방 블라인드를 30퍼센트 위치로 맞춰줘 | `cl:258:targetPositionLiftPercent100ths` | 3000±300 | 0 |

발화는 Fast-Path 미등록 동사(온도/퍼센트)를 골라 LLM 경로를 타게 했다. 시나리오·목표값은
`e2e_control.py` 상단 `SCENARIOS` 에서 조정한다.

## 대화 이력 (D29)

제어 시나리오가 끝나면 같은 발화들이 `user_id="e2e"` 스레드의 checkpoints 에 durable 저장되어 있으므로,
이어서 조회 RPC 를 실제 gRPC 로 왕복 검증한다(헬퍼 단위테스트 `test_chat_history.py` 가 못 보는 **서비서
배선 + 실제 checkpointer** 실증):

| 검증 | 방식 |
|---|---|
| `ListChatSessions` | 방금 전송한 세션이 목록에 전부 있고, `preview`(자동 세션 제목)·`last_active_at` 채워짐 |
| `GetChatHistory` | 한 세션의 이력에 내 발화(`role:user`, 본문 매칭) + 응답(`role:assistant`) 왕복이 담김 |
| 본인 격리 | 타 `user_id`("intruder")로 같은 `session_id` 조회 → **빈 이력**(thread_id LIKE 게이트, §29.1) |

결과는 제어 결과와 합산되어 최종 종료 코드에 반영된다(`제어 N + 이력 3`).

## 커버리지 경계

- sim에 능력 기기가 없어 **미포함**: `moveToHue`/`moveToSaturation`(컬러광은 ColorTemperature only),
  `setFanMode`/`setFanPercent`(FanControl 기기 없음), OperationalState 커맨드(washer가 커맨드 미구현),
  `setpointRaiseLower`(상대 증감 — 자연어로 결정적 유도 어려움). 이들은 `services/agent/test_invoke_params.py`
  단위 회귀로 커버.
- 인코딩·라우팅 계약 자체의 단위 검증은 `test_invoke_params.py` 참조.
