# Frontend 설계 (스켈레톤)

> 기술 스택: Vite + React + Vanilla CSS · **3종 독립 코드베이스 + 공유 컴포넌트 패키지 `@omnihub/ui`**(§1). 모바일 앱은 Capacitor 래핑.  
> 관련 문서: [ipc-contracts.md](ipc-contracts.md), [auth.md](auth.md), [svc-gateway.md](svc-gateway.md)

> **표기 규약 — 범위·상태는 두 축이며 서로 독립이다(혼동 주의):**
> - **설계 상태**: `✅ 완결` / `⬜ 미착수`. (설계 = 화면·계약·데이터 모델이 확정됐는가)
> - **구현 범위**: `MVP` 출시 포함 / `post-MVP` 출시 이연. (코드를 지금 짜는가, 나중에 짜는가)
>
> **"post-MVP"는 *구현 시점*만 가리키며 *설계 미완*을 뜻하지 않는다.** 예: **평면도(§13)는 설계 ✅ 완결 · 구현 post-MVP 이연**(MVP 출시는 카드 그리드, 평면도는 순수 enhancement). 따라서 post-MVP 항목도 "예상 화면/계약"은 §13처럼 그릴 수 있다. **전체 범위·상태의 정본 원장은 §11-9**(아래 표기는 모두 그곳을 가리킨다).

---

## 1. 역할 — 3종 독립 클라이언트 (2026-06-18 확정)

OmniHub 프런트엔드는 신뢰 수준·인증 경로·역할이 다른 **3종의 독립 클라이언트**로 구성한다 — **각각 완전 별도 코드베이스 + 공유 컴포넌트 패키지**(기기 카드·제어 위젯·WS 클라이언트·디자인 토큰 등). 모두 Tyk API Gateway 뒤에서 JWT 인증 후 REST/WebSocket으로 통신한다.

| 클라이언트 | 단말 | 인증 | 역할 |
|---|---|---|---|
| **월패드 앱** | 세대 거치 공용 월패드/패드 | 기기 Client Credentials 로그인(Gateway 신원-매핑 `omnihub:resident` baseline — 기기 신원) + **chat 시 사용자 PIN 위임**(Gateway 중개, `auth.md §2.9`) | 기기 상태 보기 · 명령 제어 · 발화자 식별 chat |
| **관리자/사용자 웹** | 데스크톱/브라우저 | aib-auth Browser SDK OAuth(ID/PW) | 일반 사용자 대시보드 + Agent Chat(개인 세션 신원, PIN 위임 불요 §11-6) + 관리(`admin:*` scope) |
| **모바일 앱** | 개인 스마트폰(Capacitor) | Browser SDK OAuth + Passkey/생체 + presence(✅ G2 옵션 1 — 홈 WiFi BSSID+TTL 자가보고, 지오펜스 iOS wake 보조) | 개인 제어 · **Agent Chat(개인 세션 신원 — 주머니 속 개인비서, PIN 위임 불요)** · 재실 presence · Matter 커미셔닝 네트워크 설정 · 민감정보 열람 |

```
각 클라이언트 → Tyk API Gateway (Port 8080)
                  ├── REST       /api/*    → Go Gateway
                  └── WebSocket  /ws       → Go Gateway → Agent gRPC Streaming (chat)
공유: @omnihub/ui (컴포넌트·WS 클라이언트·디자인 토큰)
```

> **재구성 완료(2026-06-18):** §2~§10의 단일 SPA 시절 서술을 3종 클라이언트로 재귀속 완료했다 — §2 제어 풀 캔버스+chat 드로어=**월패드 앱**, §3 chat WS·§5 데이터 소스·§7 MSW·§8 ICD 롤백 위젯=**공유**(`@omnihub/ui`/공통 계약), §9 마스킹=**개인 단말 B만 유효**(A 월패드는 프로필 surface 제거로 N/A 2026-06-21 / B 모바일·웹 Revealed), §10 커미셔닝 수신=**대시보드(월패드·웹)** + 설정은 모바일(§12). 클라이언트 전용 상세: 월패드=§2·§4·§9-A, 관리자/사용자 웹=§11, 모바일 앱=§12.

---

## 2. 월패드 앱 — 제어 풀 캔버스 + chat 호출 드로어 (3종 #1)

> **귀속(2026-06-18, 레이아웃 2026-06-21 개정):** 본 §2 제어 풀 캔버스+chat 드로어는 **월패드 앱**(3종 #1, §1)의 전용 레이아웃이다. 세대 거치 공용 단말로 화면 크기가 고정되어 있어 모바일 리플로우는 적용하지 않는다(개인 모바일 앱은 별도 코드베이스·자체 레이아웃 — §12). 관리자/사용자 웹은 전용 라우팅을 쓴다(§11).

세대에 거치된 대형 스마트 월패드(Wallpad)는 **누구나 다가와 즉시 기기를 조작하는 공용 제어 패널**이다. 개인 계정 관리를 개인 단말로 이전하고(2026-06-21), **chat이 이름+PIN 인증의 일시적 사용**임을 반영해, 레이아웃을 **제어 풀 캔버스 + chat 호출 드로어**로 확정한다 — chat을 상시 pane으로 두는 건(구 2-pane) PIN 인증·일시 사용 특성상 과대라 폐기(대부분 시간 빈 채로 대기). 구 3열 와이드 그리드도 폐기.

> **사용 패턴이 다르다(2026-06-21 확정)**: **기기 제어 = 상시·공용·무PIN**(Gateway 신원-매핑 `omnihub:resident` baseline) → **항상 보이는 베이스 레이어(풀 캔버스)**. **chat = 의도적·PIN 인증·일시적**(이름+PIN→잠시→만료) → **상시 pane 아님, 헤더 버튼으로 호출하는 우측 드로어**. 웹 홈(§11-6)은 개인 단말이라 chat 주(상시 스파인)지만, 월패드는 공용·인증형이라 제어 주·chat 호출형. 같은 `@omnihub/ui` 공유 컴포넌트(기기 위젯·chat 프리미티브, §11-11).

```
+-----------------------------------------------------------------+
| Logo   위치·시간   날씨        [미할당*]      [💬 대화]            |  ← 헤더 (*정보성)
+-----------------------------------------------------------------+
|  기기 제어 — 풀 캔버스 (상시·무인증 baseline)                     |
|   공간 탭(거실/안방/주방) 또는 공간 평면도                         |
|   ▸ MVP 출시: 매터 기기 카드 그리드 (역할별 §5)                  |
|   ▸ 구현 이연(설계 ✅ §13): 공간 평면도 + 기기 핀 (월패드 1차)    |
|   On/Off·슬라이더 (Optimistic UI §8)                            |
+-----------------------------------------------------------------+
   [💬 대화] → 이름 선택 + 4~6자리 PIN → 우측 chat 드로어 슬라이드
              → 무활동 타임아웃/세션 종료 시 자동 닫힘(재인증)
```

### 1) 제어 풀 캔버스 (베이스 레이어) + chat 호출 드로어
*   **헤더**: Logo · 위치/시간 · 날씨 · **미할당 기기 배지**(U9 `unassigned_changed` — **정보성 only**: "새 기기 N — 폰/웹에서 배정" ambient 알림, 월패드 액션 없음) · **[💬 대화]**(chat 호출). 커미셔닝 결과(U10)는 토스트. **설정 ⚙·관리 모달 없음**(2026-06-21 — 관리·프로필·계정 전부 개인 단말로 이전, 아래 §2-3).
*   **베이스 — 기기 제어 풀 캔버스(상시·무PIN)**: Gateway 신원-매핑 `omnihub:resident` baseline이라 **누구나 무PIN(기기 인증)으로 보기/제어**. 공간 탭(또는 평면도 방) 선택 → 해당 공간 기기 표출.
    *   **제어 surface = 카드 그리드(MVP 출시) → 평면도(구현 post-MVP, 설계 ✅ §13)**: MVP 출시는 **매터 기기 카드 그리드**. **평면도 프리미엄 = 공간 평면도 + 기기 핀 — 월패드가 1차 타깃**(풀 캔버스라 "너무 작게" 문제 없음·핀 직접 제어 가능, 방별 상태 틴트로 glanceable 홈 개요). 평면도는 **설계 ✅ 완결(§13)·구현만 이연**이며 순수 enhancement — 좌표 미설정 기기·평면도 미작성 세대는 **그리드 폴백**. 공간 기하 인프라(방 폴리곤·기기 x/y §5 확장·`/admin/spaces` 오서링)는 웹과 공유(§13). 웹은 좁은 패널이라 평면도=개요 보조, 월패드는 풀 평면도. (범위·상태 정본=§11-9 원장.)
    *   카드/핀 **타입 표시명=`device_type`→canon ko**(§5 D25), **제어 위젯=실제 cluster set Compose**(타입/능력 분리, D25 §25.1). **역할(role)별 렌더링**(§5): `infra`=미표시 · `controller`=자동화 트리거 소스 · `sensor`=상태 표시(+트리거) · `target`만 제어 위젯. 조작 시 0.0초 선반영(Optimistic UI, §8 ICD 위젯 공유).
*   **chat — 호출형 우측 드로어(PIN 인증·일시)**: 헤더 **[💬 대화]** 탭 → **이름 선택**(목록 = Gateway `GET /api/wallpad/members`, `{id, name}`만 투영 — `svc-gateway.md` 인증 관련) **+ 4~6자리 PIN 위임**(월패드가 Gateway `POST /api/wallpad/chat-auth` 호출 → Gateway가 `gateway-s2s` 자격으로 `IssuePinToken`·OTT 대행, `auth.md §2.9` (B) Gateway 중개) → **우측 드로어 슬라이드**로 임시 오픈, 실제 사용자 신원에 바인딩(개인화·도구 인가·attribution). PIN 토큰은 거주자 baseline로 down-scope(admin:*·critical 제외, §9-A 불변식). **무활동 타임아웃/세션 종료 시 드로어 자동 닫힘·재인증** → 제어 풀 캔버스 복귀. 스트리밍 + 자동화 제안 시 **[수락/거절] 카드**. 개인 단말(웹·모바일)은 개인 세션이라 PIN 위임 불요(§11-6 대조).
*   **월패드 PIN = chat 발화자 식별 전용(2026-06-21)**: 관리 모달·본인 민감정보 열람이 월패드에서 제거되면서(§2-3·§9-A N/A), 월패드의 PIN 위임은 **chat 1곳만** 쓴다("이름+PIN → 잠시 → 3분 무활동 닫힘"). (민감정보 열람·관리는 개인 단말 — 거기선 개인 세션 신원이라 PIN 불요.)
*   **PIN 위임 chat 세션 상태머신 (2026-06-21 확정)**:
    ```
    [CLOSED] 제어 풀 캔버스 ──[💬 대화]──▶ [AUTH] 이름 피커(가족 profiles) + PIN(4~6자리)
       PIN 불일치→재시도 / aib-auth 연속실패 잠금(pin_locked)→"잠금, 잠시 후"
       성공: 웰패드→aib-auth IssuePinToken{user_id,pin}→PIN 토큰→(웰패드)OTT→WS
    [ACTIVE] 우측 드로어(사용자 신원 바인딩, 스트리밍·제안 카드)
       ──▶ [CLOSED] ① 무활동 3분  ② 사용자 닫기  ③ PIN 토큰 만료(재인증 실패)
              → 대화 클리어 + 드로어 닫힘 + 제어 복귀
    ```
    *   **A. 무활동 타임아웃 = 3분**(§9-A 재마스킹과 동일 ephemeral 통일) — 조작 없으면 자동 닫힘.
    *   **B. 닫힘 시 대화 = 클리어**(공용 단말 프라이버시 — 다음 사람이 이전 대화 미열람). 재진입=새 세션.
    *   **C. silent 재인증 불가(제약)**: PIN 토큰은 `refresh 없음`·단기(auth.md §2.9)라 만료 시 새 OTT 발급 실패→WS close. 웹·모바일(개인 세션 JWT로 ~15분 silent OTT 재발급)과 달리 월패드는 **만료=세션 종료, "세션 만료 — 다시 인증" 후 재-PIN**.

### 2) 고정 와이드 캔버스 (월패드/태블릿 거치 전제)
*   월패드 앱은 **가로 1024px 이상 고정 거치 단말** 전제이므로 제어 풀 캔버스를 상시 노출하며, **스마트폰 리플로우(1열 스택)는 적용하지 않는다** — 개인 스마트폰은 별도 모바일 앱(§12)이 담당하기 때문이다(단일 SPA 시절의 `@media` 리플로우 폐기).
*   태블릿 거치(세대 보조 패드)는 월패드 앱과 동일 코드베이스로 제어 풀 캔버스를 공유한다.

### 3) 보안 가드 — 2중 + 관리 전면 이전 (Resident Administration & Security)
공용 월패드는 **제어 풀 캔버스 + chat(PIN)만** 갖고, **관리·프로필·민감정보·계정은 전부 개인 단말로 이전**한다(2026-06-21 — 관리 오버레이 모달 폐기). 공용 단말 오동작·악의적 조작 방어는 **2중 가드**로 충분하다(구 3중의 "2단계 관리 모달"은 surface 자체가 사라져 제거).

*   **이전된 것(월패드에 없음)**: 기기 배정·공간 관리·가족 로스터·본인 민감정보 열람·개인 계정(프로필·메신저·비번/PIN/Passkey)·확장·리포트 → **웹 `/admin/*`·`/profile`(U12)·모바일**. 미할당 기기도 거기서 배정(월패드는 정보성 배지만). 즉 월패드엔 *관리 surface가 없다* → 잠금/마스킹 대상도 없다.
*   **1단계: 스코프 기반 동적 UI 렌더링 — 3종 공통**
    *   세션 시작 시 활성 스코프(`user_scopes`)를 프론트 상태로 관리. `omnihub:resident` 결여 세션은 진입 원천 차단(403). (월패드는 Gateway 신원-매핑 `omnihub:resident`라 baseline 보기/제어만 노출 — critical·admin:* 컴포넌트는 애초에 없음.)
*   **2단계: 고위험(critical) 재인증 장벽 — 단말별 분리 (2026-06-18 개정)**
    *   고위험 critical 작업(공간/기기 삭제, 게스트 도어 PIN 발급, **확장 삭제(remove/deprovision)**)은 `/auth/token/elevate`(**PASSWORD / MFA / PASSKEY**)로 얻는 5분 `omnihub:critical` 임시 승격을 요구합니다. (커미셔닝은 2026-06-22 resident 하향 — 승급 불요, auth.md §2.5.)
    *   ⚠️ **PIN은 승격에 쓸 수 없습니다**(v0.11.0 — PIN=위임/신원 전용). 따라서 **공용 월패드는 critical을 지원하지 않습니다** — 월패드는 **baseline 보기/제어 · 발화자 식별 chat(§2.9, PIN 위임) 전용**입니다. 자녀·손님이 공용 월패드에서 파괴적/물리 명령을 내릴 경로 자체가 없습니다.
    *   *개인 모바일 앱(Capacitor)*: 네이티브 생체(**Passkey** FaceID/지문) elevate 서명으로 critical 승격을 수행합니다.
    *   *관리자/사용자 웹*: **PASSWORD** 또는 **MFA(TOTP)** elevate로 critical 승격을 수행합니다.


---

## 3. 채팅 & 실시간 WebSocket 프로토콜

```
연결: wss://gateway/ws                          ← Keyless 연결 (URL에 보안 정보 없음)

[핸드셰이크: 연결 오픈 직후 5초 이내 송신 필수]
송신 (인증):
  { "type": "auth", "token": "<auth-server로부터 발급받은 일회용 OTT>" }
  ※ 인증되지 않은 연결은 5초 후 서버에 의해 강제 종료됩니다.

[주기 재인증: 매 ~15분마다 조용히 실행]
송신 (재인증):
  { "type": "auth", "token": "<새롭게 발급받은 일회용 OTT>" }
  ※ 재인증 누락 시 세션 창 만료로 연결이 종료됩니다.

송신 (채팅):
  { "type": "chat", "message": "거실 불 꺼줘", "session_id": "debug-sess" }

수신 (채팅 스트리밍 토큰):
  { "type": "chat", "token": "거실" }
  { "type": "chat", "token": " 조명을" }
  { "type": "chat", "done": true }

수신 (에러 발생 시):
  { "type": "chat", "error": "에러 내용" }

수신 (자동화 제안 푸시):
  { "type": "automation_suggestion", "id": "sug-001", "text": "매일 밤 11시 거실 소등 규칙을 추가할까요?" }

수신 (기기 상태 실시간 변경 푸시):
  { "type": "device_state", "node_id": "node-0001", "ep": 1, "attribute": "onOff", "value": 0 }

수신 (확장 라이프사이클 상태 변경 푸시 — 대시보드, §11-5):
  { "type": "extensions_changed", "name": "kma", "extension": { /* sys:extensions[name] 스냅샷: catalog/desired/actual/status/config_version */ } }
  { "type": "extensions_changed", "name": "kma", "removed": true }   // Remove(deprovision) 시
```

> Gateway→대시보드 WS 푸시 전체: `chat`·`automation_suggestion`·`device_state`·`unassigned_changed`(§10-A)·`commissioning_result`(§10-B)·`extensions_changed`(§11-5).

---

## 4. 인증 & 인가 흐름

*   **일반 브라우저/모바일 환경**: `aib-auth` Browser SDK를 통해 대화형 OAuth 2.0 로그인(ID/PW)을 수행하여 사용자 JWT 토큰을 취득합니다.
*   **공용 월패드(Wallpad) 환경 (자동 로그인)**:
    *   Vite 환경변수 또는 디바이스 판정이 `WALLPAD`인 경우, 사용자 직접 로그인 과정을 우회하고 월패드 자체 자격증명(Client Credentials)으로 백채널 `POST /idp/auth/token`을 호출해 **자신을 식별하는 client 토큰 1개**(`sub=wallpad-s2s`, scope·audience 분리 없음)를 발급받는다. 이 토큰으로 **Tyk/Gateway 공개 경로만** 사용하고 aib-auth `/internal`엔 닿지 않는다(`auth.md §2.1`).
    *   **baseline 보기/제어(무PIN)**: client 토큰을 Bearer로 `/api` REST 호출 → **Gateway가 월패드 신원(`X-User-Role=SERVICE` + wallpad client_id)→`omnihub:resident` 세션 매핑**(scope는 aib-auth가 아니라 Gateway가 부여). 실시간 `device_state`는 keyless WS + **in-band client 토큰** → Gateway 로컬 검증·동일 매핑 → 기기 세션(user 없음, `auth.md §2.1` ④[B]·W1). **OTT·auto_grant 미사용**(과거 `{auto_grant:true}` OTT 주입 서술은 aib-auth 미실재 동작 → 폐기).
    *   **단 이 Gateway 신원-매핑 baseline 경로는 기기 기본 보기/제어(및 `device_state` 실시간 푸시)용**이다. **chat은 발화자 식별을 위해 사용자 PIN 위임 경로**(가족 선택 + PIN → 월패드가 **Gateway `POST /api/wallpad/chat-auth` 호출**(client 토큰) → Gateway가 `gateway-s2s` 자격으로 aib-auth `IssuePinToken`·OTT 대행 → OTT → WS in-band 승급 ④[A]·⑤)를 거쳐 **실제 사용자 신원**으로 연결한다(정본 `auth.md §2.9` (B) Gateway 중개 — 월패드는 `/internal` 미접근).
*   **공통 인가 게이팅**:
    *   API Gateway(Tyk) 및 Go Gateway는 `X-User-Scopes`에 들어있는 스코프 목록을 단일 인가 근거로 삼습니다.
    *   일반 제어 및 대시보드 조회 화면은 `omnihub:resident` 스코프(거주자 기본 권한)만으로 통과되나, 기기 삭제/추가/게스트 PIN 등의 고위험 행위는 `/auth/token/elevate`(**PASSWORD/MFA/PASSKEY** — PIN 불가, v0.11.0)로 얻은 `omnihub:critical` 스코프를 추가로 획득하는 일시적 승격(Elevation) 흐름을 따릅니다. **단 이 critical 승격은 개인 모바일 앱·관리자 웹에 한정**되며, **공용 월패드는 critical 미지원**입니다(§2 3)-3단계).

---

## 5. 대시보드 데이터 소스

| 항목 | API 엔드포인트 | 요구 스코프 |
|---|---|---|
| 공간 목록 | `GET /api/spaces` | `omnihub:resident` |
| 기기 상태 | `GET /api/devices` | `omnihub:resident` |
| 날씨 | `GET /api/weather` | `omnihub:resident` |
| 기기 수동 제어 | `POST /api/devices/control` | `omnihub:resident` |
| 자동화 규칙 목록 | `GET /api/automation/rules` | `omnihub:resident` |
| 자동화 제안 목록 | `GET /api/automation/suggestions` | `omnihub:resident` |
| 기기 타입 canon | `packages/device-canon/device-types.json`(정적 공유 파일 — **빌드 번들**, 아래 에셋 배포 전략) | — |

> **공유 정적 에셋 배포 전략 — 번들 vs 서빙(2026-06-22 확정).** 3종 클라이언트가 같은 정적 에셋을 쓰되, 성격에 따라 배포가 갈린다.
>
> - **장치 아이콘 = 빌드 번들**(`packages/device-canon` 소스 → 각 빌드에 동봉; canon JSON은 agent(Python)+UI 공통 로드, SVG는 `@omnihub/ui`). 근거: ① **모바일(Capacitor)은 오프라인 로컬 번들**이라 런타임 URL 의존 불가 — 이 제약이 전략을 결정, ② 모든 기기 카드·전 클라이언트·**상시** 쓰는 유비쿼터스 프리미티브라 서버 왕복·FOUC 회피, ③ 작고 안정적. `currentColor`라 같은 소스 = 동일 렌더(클라이언트별 테마만 분기).
> - **평면도 템플릿 = 온디맨드 서빙**(§13-7) — `web` 정적 컨테이너 공유 경로(`/assets/floorplan-templates/…`)에서 오서링 시 fetch. 근거: ① **오서링 전용**(bootstrap/setup 1회)이라 메인 번들 인플레 불요, ② **무거움**(평면도 SVG+zones.json), ③ 주 소비=웹·월패드(setup), **모바일은 평면도 미오서링이라 미번들**. web·월패드 빌드가 **한 copy를 공유 fetch**(각 빌드 중복 동봉 회피 — 새 ingress의 web 컨테이너가 두 빌드+`/assets` 동시 호스팅).
>
> 즉 **아이콘=오프라인·유비쿼터스→번들 / 템플릿=오서링·무거움→서빙**. 렌더 합성(§13)은 *템플릿 기하(서빙) + 세대 device_placement(백엔드 `/api/…`) + 아이콘(번들 canon)* 3소스를 아이콘 canon 공유키(§13-6③)로 잇는다.

### 기기 명명·역할 모델 (D25, 2026-06-20 반영)

`DESIGN.md` D25 §25.1~25.4 정합. 프론트는 기기를 **식별자(고정)·표현(지역화)·역할(파생)** 3축으로 다룬다.

*   **타입 표현 = canon 친화명.** `GET /api/devices`의 각 기기(assigned reg·unassigned 카탈로그 모두)는 **`device_type`(숫자, Matter Device Type ID)**를 담는다. 프론트는 정적 canon `device-types.json`(`device_type_id → {en, ko}`)을 로드해 **ko를 사용자 표시명**으로 쓴다(`257→밝기조절 조명`, `514→블라인드`). 키는 **device_type_id 공간**이며 **cluster_id가 아니다**(예: 514=블라인드 device_type ≠ cluster 258). canon-miss/미번역은 en 폴백 → 일반 라벨로 graceful degrade. 인스턴스 사용자 라벨(`label`)이 있으면 그것이 우선, 없을 때 canon ko 폴백.
*   **표시 우선순위**: ① 사용자 `label`(있으면) → ② canon ko(`device_type`) → ③ en → ④ 일반 라벨. **cluster-set으로 타입명을 추측하지 않는다**(§25.1 — 구 추론 폐기).
*   **역할(role) = cluster set 파생**(표시 힌트는 device_type, 능력 진실은 cluster). 카드 렌더링·필터 정책:
    | 역할 | 판별 | 프론트 처리 |
    |---|---|---|
    | `target`(제어 대상) | OnOff·LevelControl·WindowCovering(258)·DoorLock(257)·Valve·Thermostat 등 제어 server cluster | 제어 위젯 노출 + chat 제어 |
    | `controller`(입력) | Switch(59)/이벤트 방출 | **제어 토글 없음** — 자동화 트리거 소스로 표시(아래) |
    | `sensor`(관측) | 측정 cluster만 | 상태 표시(+트리거 소스) |
    | `infra`(은닉) | 제어/측정 cluster 없음(RootNode·Aggregator) | **카드 미표시** |
*   **controller = 자동화 트리거(Matter 바인딩 미채택, §25.2).** "이 버튼으로 저 기기 켜기"는 **기기 직결 바인딩이 아니라 자동화 룰**(트리거=버튼 Switch 이벤트, 액션=대상)로 만든다. 자동화 규칙 편집 UI(§11-2)는 controller 기기를 **트리거 소스 후보**로 노출하며, 액션 대상 범위는 Matter 기기에 국한되지 않는다(자동화 액션 공간 = `control`·`direct_control`·`notify` 등). 별도 바인딩 UI는 두지 않는다.

---

## 6. 의사결정 사항 및 미결 사항

* **대시보드 실시간 갱신 방식 (확정)**: **WebSocket 실시간 푸시(WebSocket Push)** 방식을 사용한다. Gateway가 Redis 기기 상태 변경을 감지하면 연결된 클라이언트 WebSocket 채널로 `device_state` 이벤트를 즉각 브로드캐스트하여 0.1초 만에 화면 UI를 동화한다.
* **기술 스택 확정 (확정)**: **Vite + React + Vanilla CSS** · 3종 독립 코드베이스 + 공유 `@omnihub/ui`(§1). 모바일은 Capacitor 네이티브 래핑.
*   **Passkey 등록 UI 흐름 (✅ 해소 2026-06-21)**: aib-auth Browser SDK `passkeyRegisterInitiate/Verify`·`deletePasskey`·`getMFAStatus().passkeys`로 backed. 귀속=웹 `/profile` 계정·보안 섹션(§11-6-b U12) + setup 마법사 스텝5(§11-12). 별도 규격 신설 불요.
*   **모바일 앱 = Capacitor 네이티브 (확정)**: 단일 SPA의 반응형 리플로우/PWA 오프라인 방식은 폐기하고, 개인 모바일은 별도 Capacitor 앱(§12)으로 구현한다(네이티브 생체·Matter SDK·presence 백그라운드 wake 의존).

---

## 7. MSW (Mock Service Worker) 격리 개발 및 E2E QA 사양 (D23-6)

백엔드 인프라가 미작동하는 상태에서도 프론트엔드 UI/UX, 글래스모피즘 CSS 스타일링, 실시간 차트/스트리밍 렌더링 성능을 독립적으로 QA 완료하기 위해 **MSW v2** 기반의 독립 모킹 환경을 적용합니다.

### 1) REST API Mocking 핸들러 사양 (`mocks/handlers.ts`)

*   **`GET /api/spaces` (공간 목록)**
    *   반환값: `[ { "id": "space-living", "name": "거실" }, { "id": "space-bedroom", "name": "안방" } ]`
*   **`GET /api/devices` (기기 목록)**
    *   반환값: `assigned` 기기 리스트. 각 기기는 **`device_type`(canon 키, §5 명명·역할 모델) + `clusters`(능력)**를 함께 담아 canon ko 해소·역할 분기·제어 위젯 구성을 모두 테스트 가능케 한다. cluster ID는 Matter 표준을 정확히 사용한다(혼동 주의: device_type ≠ cluster_id):
        *   조명 — `device_type: 256`(OnOffLight→"조명"), clusters `{6: OnOff}` (디밍형이면 `device_type: 257`·clusters `{6, 8(LevelControl)}`)
        *   도어락 — `device_type: 10`(DoorLock→"도어락"), clusters `{257: DoorLock}` *(구 mock `cl:101` 은 오류 — DoorLock cluster = **257**)*
        *   온습도센서 — `device_type: 770`(TemperatureSensor→"온도 센서"), clusters `{1026: TemperatureMeasurement, 1029: RelativeHumidityMeasurement}`
        *   블라인드 — `device_type: 514`(WindowCovering→"블라인드"), clusters `{258: WindowCovering}` *(구 mock `cl:8` 은 오류 — cl:8=LevelControl/밝기, WindowCovering cluster = **258**)*
*   **`GET /api/automation/rules` (자동화 규칙 목록)**
    *   반환값: 가상의 자동화 규칙 객체 배열.
*   **`POST /api/automation/rules` / `PATCH /api/automation/rules/:id`**
    *   반환값: 인메모리 배열 상태를 변환하고 변경된 규칙 객체 반환.

### 2) WebSocket Mocking 및 스트리밍 시뮬레이션 사양

MSW의 `ws` 모듈을 이용하여 게이트웨이 웹소켓 엔드포인트(`ws://localhost:8080/ws`)를 가로채고(Intercept) 실시간 이벤트를 시뮬레이션합니다.

*   **인증 및 타임아웃 모사 (D23-2 G4)**
    *   웹소켓 연결 오픈 후 **5초 이내**에 클라이언트로부터 `{ "type": "auth", "token": "..." }` 메시지가 전송되는지 감시합니다.
    *   5초가 경과해도 인증 메시지가 없으면 워커가 강제로 연결을 종료(`close(4003)`)하여 실제 게이트웨이의 보안 동작을 검증합니다.
*   **실시간 채팅 스트리밍 모사**
    *   클라이언트가 `{ "type": "chat", "message": "..." }` 메시지를 전송하면, 워커는 150ms 간격으로 스트리밍 토큰 조각을 응답 송신합니다.
    *   패킷 순서:
        1. `{ "type": "chat", "token": "에이전트가" }`
        2. `{ "type": "chat", "token": " 요청하신" }`
        3. `{ "type": "chat", "token": " 제어를 실행했습니다." }`
        4. `{ "type": "chat", "done": true }`
*   **자동화 제안 팝업 테스트**
    *   사용자가 채팅창에 **"제안"** 또는 **"추가"**라는 단어를 포함해 전송할 경우, 스트리밍 토큰 송신 직후 가상의 자동화 제안 카드 패킷을 전송해 UI 팝업을 연동 테스트합니다.
        *   `{ "type": "automation_suggestion", "id": "sug-mock-001", "text": "매일 저녁 11시 거실 소등 규칙을 자동 생성할까요?" }`
*   **무작위 상태 변경(Telemetry) 시뮬레이션**
    *   인증 완료 상태가 유지되는 동안, 워커는 매 10초마다 무작위 타이머를 구동하여 가상 기기의 온/오프 상태나 센서 수치(예: 거실 온도 $24.5^\circ\text{C} \rightarrow 25.1^\circ\text{C}$)를 브로드캐스트합니다.
        *   `{ "type": "device_state", "node_id": "node-0001", "ep": 1, "attribute": "onOff", "value": 1 }`
        *   이를 통해 프론트엔드가 실시간 푸시 패킷을 정상 수신해 화면의 컴포넌트 상태를 리액티브하게 변경(0.1초 선반영)하는지 검증합니다.

---

## 8. ICD (Intermittently Connected Device) 지연 제어 및 Optimistic 롤백 UI 설계 (D23-6)

> **귀속(2026-06-18):** 본 상태 머신·롤백 엔진은 **공유 컴포넌트 패키지 `@omnihub/ui`의 기기 제어 위젯**에 구현하여 3종 클라이언트(월패드·웹·모바일)가 동일하게 재사용한다(§1). 클라이언트별 중복 구현 금지.

배터리 구동형 매터 기기(ICD)의 지연 통신 상황에서 오동작을 예방하고 일관된 상태 변화 피드백을 제공하기 위해, 기기 제어 위젯은 **Optimistic UI 갱신** 및 **비동기 롤백 상태 머신**을 탑재하여 제어합니다.

### 1) 기기 카드 컴포넌트 상태 머신 (Component State Machine)

각 기기 제어 노드(`node_id:endpoint_id:attribute` 복합 키)는 다음과 같은 UI 렌더링 상태를 전이합니다.

```mermaid
stateDiagram-v2
    [*] --> IDLE : 초기 렌더링 (캐시 상태 반영)
    IDLE --> PENDING : 사용자 조작 발생 (Optimistic 즉시 갱신 + 소켓 송신)
    PENDING --> IDLE : 타임아웃 전 WS device_state 수신 성공 (타이머 폐기)
    PENDING --> ROLLBACK : 타임아웃 만료 또는 제어 실패 패킷 수신
    ROLLBACK --> IDLE : 이전 상태 복구 완료 및 에러 토스트 노출 (3.5s 후 자동 복구)
```

1.  **`IDLE` (대기 상태)**
    *   현재 백엔드(Redis 캐시 및 DB)의 동기화 상태와 일치하며 추가 애니메이션이 없는 표준 렌더링 상태.
2.  **`PENDING` (지연 대기 상태)**
    *   사용자가 토글을 클릭하거나 슬라이더를 옮기면, 상태를 화면에 즉각(0.0초 선반영) 반영하되, 최종 상태 보고(`device_state`)가 도달하기 전까지 기기 카드를 지연 대기 상태로 유지합니다.
3.  **`ROLLBACK` (상태 복구 상태)**
    *   제어 실패 또는 타임아웃 만료 시, UI 상태를 조작 이전의 값(`prevValue`)으로 강제 롤백하고 상태를 정리하는 과도기 상태.

### 2) UI/UX 시각적 피드백 규격

*   **컴포넌트 비활성화 (Control Locking)**
    *   `PENDING` 상태가 유지되는 동안, 해당 기기 카드의 스위치, 슬라이더, 제어 버튼 영역은 **조작 불가(disabled/pointer-events-none)** 상태로 잠금 처리되어 사용자의 불필요한 연속 중복 클릭을 방지합니다.
*   **대기 오버레이 애니메이션 (Visual Overlay)**
    *   `PENDING` 상태 동안 해당 카드 내부 또는 제어 토글 상단에 **부드럽게 회전하는 반투명 CSS 로딩 스피너(Spinner)** 또는 **오버레이 펄스(Pulse) 애니메이션 효과**를 겹쳐 그려, 시스템이 통신 지연 상태에 있음을 인지시킵니다.
    *   Vanilla CSS 트랜지션을 주어 스피너 노출 및 흐림(Blur) 처리가 이음새 없이 페이드인/아웃되도록 마감합니다.

### 3) 타임아웃 예외 처리 및 롤백 엔진 동작 사양

*   **타임아웃 감지 타이머 작동**
    *   기기 제어 패킷(`type: "control"`) 송신 즉시, 브라우저 런타임 메모리의 `pendingRef` 맵에 `setTimeout` 타이머와 이전 상태 값(`prev`)을 등록합니다.
    *   **임계 시간(Timeout Deadline)**: 기본 **2.0초**를 기준선으로 하되, 기기 유형이 수면 주기(Sleep Cycle)가 긴 ICD인 경우 최대 **5.0초**까지 유동적으로 타이머 시간을 조절 적용합니다.
*   **성공 케이스 (WS Telemetry 선도착)**
    *   제한 시간 내에 WebSocket을 통해 해당하는 `node_id`, `ep`, `attribute`가 매칭되는 `{ type: "device_state", value: ... }` 패킷이 수신되는 경우:
        *   등록된 `setTimeout`을 클리어하고 `pendingRef`에서 제거합니다.
        *   스피너를 걷어내고 기기 카드를 정상 `IDLE` 상태로 복귀시킵니다.
*   **실패 케이스 (타임아웃 만료 또는 에러 수신)**
    *   제한 시간이 경과하도록 매칭되는 패킷이 도착하지 않거나, 소켓으로 `{ type: "chat", error: "..." }` 등의 직접적인 에러 패킷이 반환될 경우 타이머 핸들러가 가동됩니다.
        1.  `setStates`를 호출하여 UI 컴포넌트의 수치/상태값을 조작 이전의 캐싱 데이터(`prev`)로 즉시 되돌립니다 (Optimistic 롤백).
        2.  에러 토스트 알림창(`showToast`)을 띄워 사용자에게 실패 원인을 통보합니다 (예: `"[안방 조명] 응답 없음 - 이전 상태로 복구"`).
        3.  `pendingRef` 맵에서 해당 기기 트랜잭션 키를 제거하고 잠금을 해제합니다.

---

## 9. 세대원 프로필 민감정보 가림막(마스킹) 및 단말 환경별 보안 노출 정책 (D23-6)

[design/member-profiles.md](file:///Users/wempi/Documents/nextomnihome/design/member-profiles.md) 및 [design/auth.md §2.8](file:///Users/wempi/Documents/nextomnihome/design/auth.md)에 통합 관리되는 세대원의 극비 민감 정보(건강 상태, 복약 정보, 의존 수준 등)가 공용 거실 월패드 단말에 무방비 노출되는 사생활 침해 사고를 방어하기 위해 단말 환경 기반의 **민감정보 노출 통제 가드**를 적용합니다.

### 1) 단말 환경 식별 (Device Context Detection)

단말 성격은 **3종 코드베이스 자체로 구분**된다(별도 빌드, §1) — 단일 SPA 시절의 런타임 분기가 아니라 빌드 단위 분리다.

1.  **공용 월패드 (Shared Wallpad — 3종 #1)**
    *   *식별*: 월패드 앱 빌드(`VITE_DEVICE_TYPE === 'WALLPAD'`). ⚠️ **2026-06-21: 월패드는 세대원 프로필/민감정보 surface를 더 이상 렌더하지 않는다**(관리 모달·민감정보 열람 폐기 §2-3) → **아래 A 마스킹 정책은 적용 대상 소멸(N/A·vestigial)**. 프로필·민감정보는 개인 단말(웹 `/profile`·모바일) 전용.
2.  **개인 모바일 앱 (Personal Mobile — 3종 #3)**
    *   *식별*: Capacitor 런타임(`@capacitor/device`) 또는 모바일 빌드. 기기 잠금(Passkey/생체) 통과 개인 단말이므로 **Auto Revealed**(아래 B).
3.  **관리자/사용자 웹 (3종 #2)**
    *   *식별*: 웹 빌드. 강인증(OAuth+MFA/패스키) **개인 로그인 세션**이므로 모바일과 동급으로 본인 데이터 **Auto Revealed**(B 정책 준용). 단, 공용 PC 우려가 있는 환경은 운영 정책으로 무활동 타임아웃 재마스킹을 적용할 수 있다.
    *   **admin:* = 전 세대원 caregiver 접근(2026-06-20 확정)**: 단일세대 홈오너(=aib-auth admin)는 부모가 아동·고령을 돌보는 정당한 관리 주체이므로, **admin:* 보유 시 전 세대원 profileData(🔴 민감 포함) 열람·편집**을 허용한다(§11-10 M6/7). 비-admin 거주자는 **본인 것만**(self-service `/profile` U6). 이는 §9-A가 이연했던 "타 세대원 열람"을 **웹 admin:* 한정으로 채택**하는 것이며, **공용 월패드는 프로필 surface 자체가 제거(A N/A 2026-06-21)**되어 타 세대원 열람 경로가 원천 없다.

### 2) 단말별 노출 통제 및 마스킹(Masking) 규격

#### A. 공용 월패드(Wallpad) 환경 렌더링 정책 (⚠️ N/A — 2026-06-21: 적용 대상 소멸)
> **폐기/vestigial(2026-06-21):** 월패드가 세대원 프로필·민감정보 surface를 더 이상 갖지 않으므로(관리 모달·민감정보 열람 제거 §2-3) 본 마스킹 정책은 **적용 대상이 없다**. 월패드 PIN 위임은 이제 **chat 발화자 식별 전용**(§2-1). 아래 서술은 *역사적 근거 기록*으로 남기되 정본 아님 — 민감정보 마스킹/열람은 §9-B(개인 단말) 정책만 유효.
*   **시각적 마스킹 처리**:
    *   세대원 카드 및 프로필 **열람 화면**(월패드는 read-only)에서 이름, 닉네임, 아바타 사진은 일반 노출하되, **복약 정보, 인지/장애 등급, 극비 메모** 영역은 텍스트를 `***`로 숨기고 CSS **블러(Blur) 필터 효과(backdrop-filter: blur(8px))**와 함께 자물쇠 잠금 배지를 오버레이 렌더링합니다.
*   **잠금 해제 = 본인 PIN 신원 확립 (identity-first)**:
    *   ⚠️ **v0.11.0 정합**: aib-auth PIN은 위임(`/internal/token/pin`)·신원 전용이며 **승격(elevate)에 쓸 수 없다**. 구 "PIN→`/auth/token/elevate`→`omnihub:critical`" 방식은 폐기한다. 더불어 critical은 household 전체 게이트라, 구 방식은 **공용 단말에서 전 세대원 민감정보가 일괄 노출되던 프라이버시 구멍**이 있었다.
    *   사용자가 잠긴 민감 영역을 터치하면 **"본인 선택 + PIN(4~6자리)"** 패널을 띄운다 → Gateway PIN 위임(chat과 동일 메커니즘, `auth.md §2.9`)으로 **사용자 신원을 확립**한다.
    *   확립된 사용자 **본인의 민감정보만** 평문 **열람(read-only)**을 허용한다(2026-06-21 — 월패드 편집 제거: **프로필 편집은 개인 단말 웹 `/profile` U12·모바일 전용**, 공용 단말은 열람만). **타 세대원 민감정보는 계속 마스킹**(공용 단말 프라이버시 보존). 타 세대원 열람(보호자/돌봄)은 **공용 월패드에선 계속 이연·미지원**(디바이스-맥락 위험). 보호자 접근은 **강인증 admin 웹에서 admin:* scope로만** 제공한다(§9 device-context 3, §11-10 M6/7) — 월패드는 강인증 admin을 지원하지 않으므로 본 정책에서 제외.
    *   **자동 재마스킹**: 무활동 타임아웃 또는 세션 종료 시 즉시 `Masked` 상태로 복원한다. (critical 토큰 미사용 — 본인 데이터 열람은 baseline 신원 기반이며, 월패드는 critical 자체를 지원하지 않는다 — §2 3)-3단계.)
    *   **🔒 불변식 — 월패드는 admin:*·critical 구조적 제외(2026-06-20, B 안전 근거)**: 월패드는 양 경로 모두 거주자 baseline으로 강제 제한된다 — ① **Gateway 신원-매핑 기기 경로**=Gateway가 `omnihub:resident`만 매핑(critical·admin은 매핑 미포함, auth.md §2.1), ② **PIN 위임 경로(Gateway 중개)**=대상자 baseline ∩ `gateway-s2s ImpersonationCeiling`(거주자 baseline chat scope)이라 **대상자가 admin이어도 admin:* 탈락**(auth.md §2.9, critical도 elevatable로 제외). 따라서 §9-B의 admin:* caregiver 전원접근을 채택해도 **공용 월패드는 구조적으로 admin:*를 못 받는다**(전원접근=강인증 admin 웹·모바일 전용). **이중 안전**: 월패드는 ① admin:* 토큰을 못 받고(본 불변식) ② 프로필 surface 자체가 제거됨(§9-A N/A 2026-06-21) — 어느 한쪽만으로도 공용 단말 민감정보 노출이 불가하다.

#### B. 개인 모바일 기기(Mobile) 환경 렌더링 정책 (Auto Revealed)
*   **즉시 노출 허용**:
    *   이미 스마트폰 기기 자체 잠금(Passkey, FaceID, 지문 등) 통과 및 활성 모바일 세션 정보가 입증된 개인 기기 환경에서는, 별도의 오버레이 잠금 없이 **모든 민감 정보의 상시 노출 및 편집 입력을 즉시 허용**합니다.
    *   모바일 환경에서도 앱이 비활성화(Background)된 후 다시 포그라운드로 복귀할 시점에는 안전을 위해 1회성 네이티브 생체 인식 재검증 팝업을 거치도록 설계합니다.

---

## 10. 실시간 기기 발견 및 커미셔닝 결과 WebSocket 수신 사양 (D23-6)

[design/ipc-contracts.md](file:///Users/wempi/Documents/nextomnihome/design/ipc-contracts.md) 및 [design/svc-gateway.md](file:///Users/wempi/Documents/nextomnihome/design/svc-gateway.md)에 의거하여, 최초 발견된 미할당 매터 기기 정보 및 비동기 커미셔닝 완료 결과를 실시간으로 WebSocket을 통해 수신하여 프론트엔드 UI/UX와 리액티브하게 동기화합니다.

> **귀속(2026-06-18):** 본 WS 수신(미할당 배지·커미셔닝 결과 토스트)은 **대시보드 클라이언트(월패드·관리자/사용자 웹)**가 소비한다. 신규 기기의 **네트워크 설정·커미셔닝 개시는 모바일 앱**이 단말에서 수행하며(§12-3), 그 결과가 본 `commissioning_result`로 전 대시보드에 브로드캐스트된다. (월패드는 미할당 배지=**헤더**·커미셔닝 토스트=셸 토스트(§2 풀 캔버스 개정); 웹은 동등 컴포넌트를 셸 전역·전용 라우팅에 배치.)

### 1) WebSocket 메시지 스키마 및 프론트엔드 처리 규격

#### A. 미할당 기기 감지 이벤트 (`unassigned_changed`)
*   **패킷 구조**:
    ```json
    {
      "type": "unassigned_changed",
      "unassigned_count": 3
    }
    ```
*   **프론트엔드 동작 및 UI 갱신**:
    1.  수신 즉시 **헤더의 "미할당 기기 알림 배지"**(월패드 §2; 웹은 셸 전역 §11-7) 표시 숫자를 `unassigned_count`로 갱신합니다.
    2.  `unassigned_count > 0`인 경우, 배지 테두리에 **부드러운 주황색 펄스 애니메이션(CSS keyframe animation - Ping/Pulse)**을 트리거하여 사용자의 주의를 환기하고 즉시 기기 배정(Space mapping)을 수행하도록 시각적 힌트를 줍니다.

#### B. 비동기 커미셔닝 결과 수신 이벤트 (`commissioning_result`)
*   **패킷 구조**:
    ```json
    {
      "type": "commissioning_result",
      "ok": true,
      "node_id": "node-0003",
      "error": ""
    }
    ```
*   **프론트엔드 동작 및 UI 갱신**:
    1.  **성공 시 (`ok === true`)**:
        *   현재 활성화되어 있던 "기기 추가 진행중" 오버레이 모달을 자동으로 닫습니다.
        *   우측 상단에 3.5초간 노출되는 성공 토스트 메시지를 출력합니다 (예: `"새로운 기기(Node ID: node-0003)가 성공적으로 추가되었습니다."`).
        *   백그라운드에서 기기 목록 조회 API(`GET /api/devices`)를 즉시 다시 호출(Fetch)하여 기기 제어 패널의 카드 목록과 미할당 알림 배지를 자동으로 갱신(Auto-refresh)합니다.
    2.  **실패 시 (`ok === false`)**:
        *   진행 모달의 로딩 스피너 애니메이션을 멈추고 붉은색 경고 디자인으로 스위칭합니다.
        *   모달 본문에 에러 메시지(`error`)를 표시하고, 하단에 [모달 닫기] 및 [재시도] 버튼을 활성화하여 사용자의 조치를 돕습니다.
        *   `"기기 추가 실패: [error]"` 문구로 실패 토스트 알림을 방출합니다.

---

## 11. 관리자/사용자 일반 웹 클라이언트 (3종 #2 — 2026-06-18 확정)

데스크톱/브라우저용 **role/scope-gated 단일 웹**. 일반 거주자와 관리자를 한 코드베이스에서 권한별로 렌더링한다(별도 코드베이스, §1).

### 1) 인증·승격
*   aib-auth Browser SDK OAuth(ID/PW) 로그인 + MFA/패스키. **강인증 개인 단말이므로 critical 승격 가능** — `/auth/token/elevate`(PASSWORD/MFA/PASSKEY) → 5분 `omnihub:critical`(토픽 4). 공용 월패드와 달리 **전용 라우팅/페이지** 사용(월패드의 단일 캔버스·모달 제약 없음).
*   scope 기반 조건부 렌더: `omnihub:resident`=사용자 대시보드 · `admin:*`=관리 패널 추가 노출 · critical 컴포넌트는 승격 전 비활성.
*   **전역 critical 승격 인터셉터 (2026-06-20 확정)**: critical 작업(공간/기기 삭제 M3·M4, 확장 remove M9, 게스트 PIN M11)이 여러 라우트에 흩어져 있으므로, 승격 플로우를 **API 클라이언트 계층 단일 인터셉터로 중앙화**한다. 어떤 액션이든 백엔드가 `403 critical-required`(또는 승격 토큰 만료)를 반환하면 → 인터셉터가 **승격 모달**(PASSWORD/MFA/PASSKEY)을 자동으로 띄우고, 성공 시 **원래 요청을 자동 재개**한다. 각 페이지는 승격을 따로 구현하지 않고 호출만 한다. 셸 헤더에 승격 활성 시 **5분 카운트다운 배지**(잔여 시간 가시화·만료 임박 경고)를 표시한다. (PIN 승격 불가 — v0.11.0.)

### 2) 기능 범위
*   **사용자(거주자)**: 기기 보기/제어 · **Agent Chat 콘솔**(아래 6)) · 자동화 조회/편집 · 본인 프로필(profileData) · 메신저 ID self-assert · **본인 계정·보안(비밀번호·MFA·Passkey·PIN 등록/수정 — aib-auth 위임, 아래 6-b)** · 날씨 등 대시보드.
*   **관리자(OmniHub 도메인)**: household 설정(주소/타임존) · 공간 CRUD · 기기 할당(label+space) · 자동화 규칙 관리 · 구성원 프로필 관리 · **확장 서비스 설정**(아래 5)).
*   **first-run setup 마법사**(D5/D19): `AuthSetupClient`로 최초 관리자 생성 + household/공간 초기 구성. first-run 감지는 Gateway `GET /api/setup/status`.

### 3) 세대원 온보딩 — OmniHub 웹 담당 (2026-06-18 확정)
신규 가족의 **가입(계정 생성·비밀번호·MFA)은 aib-auth 파이프라인에 의존**하나, **"이 세대의 거주자로 만들기"는 OmniHub 관리자 웹이 담당**한다. 거주자 권한 primitive(scope·role·group)는 **`SEED_FILE`로 사전 정의**(D19)되어 있으므로, 온보딩은 **신규 멤버를 그 seed 정의 거주자 role/group에 추가하는 런타임 멤버십 할당**이다(primitive 생성 아님):
*   거주자 role/group 멤버 추가 → `omnihub:resident`가 autoGrant로 전파(seed가 role/group에 해당 scope를 autoGrant로 연결). 그룹 멤버십은 Gateway S2S(`POST /internal/groups/:id/members` — DESIGN aib-auth RP 전제 2), role 멤버십은 aib-auth admin API(단일 세대 = 홈 오너가 곧 aib-auth admin).
*   enterprise 에디션이면 `PENDING_ADMIN` 승인 처리.
*   **계정 라이프사이클(signup·비밀번호·MFA·이메일 템플릿·감사 로그)은 aib-auth 도메인** — 웹은 담당하지 않는다(`DESIGN.md` aib-auth 사용자/가족 관리 §1).

### 4) S2S 클라이언트 자격 관리 (2026-06-20 개정)
S2S client **등록·자격은 전적으로 `SEED_FILE` bootstrap 전담**이다. 대상은 세대의 고정 집합 — **gateway + 웰패드 1대**(웰패드는 세대의 단일 기기). gateway·웰패드 공히 **seed로 설정된 secret을 그대로 유지하며 세대주가 변경하지 않는다.**
*   admin 웹은 **client 목록 조회(read-only)만** 제공 — 타입·client_id·상태 표시(secret 비노출).
*   **secret 회전·자격 편집·UI 등록 모두 없음** — 어떤 S2S secret도 세대주가 바꾸지 않는다. 자격은 seed 고정이며, 변경이 필요하면 seed 재적용(운영 작업)이지 UI 경로가 아니다.
> **'자격증명 격리 제한 완화(2026-06-18 — secret 회전·UI 자격 관리 허용)'는 폐기(2026-06-20).** 세대주는 S2S secret을 관리·회전하지 않으므로 D9/D19 §1 보안 제한(자격을 UI로 관리/노출하지 않음)이 그대로 유지된다(목록 조회 read-only는 secret 비노출이라 위배 아님). KMA 등 **확장 서비스 API 키**는 bootstrap이 아니라 **확장 서비스 설정(§11-5)에서 처리**한다(2026-06-18 확정, 유지).

### 5) 확장 서비스 설정 (2026-06-18 확정)
확장 서비스(KMA 날씨·입차·헬스케어 등 — 통합사업자 검증·사용자 프로비저닝, D20)의 select·enable/disable과 **확장별 설정(API 키 포함) 입력**을 admin 웹에서 처리한다 — **bootstrap 대상 아님**(bootstrap=코어 구동 필수+가족 등록 한정).
*   **enable/disable/provision/config**: 거주자(resident) 권한. **remove만 critical**(deprovision, D20 — `extension-lifecycle.md §4`). enable 화면은 권한 매니페스트 비-게이팅 표시(critical 승격·consent 없음). 확장=OCI 컨테이너, Supervisor가 런타임 제어.
*   **확장 env 입력**(KMA_API_KEY 등 포함; volume은 카탈로그 관리·사용자 입력 없음): admin이 입력 → `Supervisor`가 **env 값으로 저장**(비밀/일반 구분 불가 → **일반으로 가정**: 재조회·편집 가능, write-only·마스킹 없음 — `extension-lifecycle.md §7.1`·`DESIGN §960`) → 확장 컨테이너 기동 시 **env로 주입**. 전체 셋 제출·**빈값=미적용**(clear 없음). 확장은 Redis·자격저장소 직접 접근 없음. ⚠️ env에 자격증명이 섞일 수 있어 `supervisor.db` 백업 암호화 권장(확장 config.yaml 평문 저장은 여전히 금지 — 자격은 Supervisor env 주입 경로만).
*   **공용 월패드 비노출**은 유지 — 확장 키 입력은 강인증 admin 웹 전용.
*   **실시간 상태 갱신 = WS `extensions_changed`**(§3). enable/disable/provision/remove 등 라이프사이클 변경 시 Supervisor 발행 → Gateway가 `sys:extensions[name]` 1-hop 스냅샷을 동봉해 전 대시보드로 푸시(`extension-lifecycle.md §8.4`, `services/gateway/extensions.go`). 확장 설정 화면은 이 이벤트를 구독해 목록·상태(actual running/stopped·`config_version`)를 라운드트립 없이 동기화한다(`removed:true` → 항목 제거).

### 6) Agent Chat 콘솔 — 웹의 중심 IA (chat-centric, 2026-06-20 확정)
데스크톱 사용자의 **자연어 제어 = 에이전트 시스템 핵심 가치**이므로, 웹은 chat을 곁다리 패널이 아니라 **정보구조의 중심 스파인**으로 둔다(GitHub Copilot Chat·Linear 어시스턴트 계열). 월패드의 "대시보드 우선 + 좌측 chat 열"(§2)과 달리, 웹 홈은 **대화 흐름 자체가 제어판**이다 — 답이 텍스트로만 오지 않고, 기기 카드·자동화 제안이 **대화에 인라인 액션 카드**로 박혀 즉시 재조작된다(공유 chat WS 프로토콜 §3 재사용).
*   **인증 = 개인 OAuth 세션 신원 그대로**(월패드와의 결정적 차이). 월패드 chat은 공용 단말이라 **발화자 식별용 PIN 위임**(`auth.md §2.9`, §4)을 거치지만, **웹은 이미 aib-auth Browser SDK 개인 로그인 세션**이므로 PIN 위임이 불요하다 — 로그인 사용자 신원이 곧 발화자다. OTT 발급(`POST /idp/auth/ott/issue`)도 autoGrant·PIN 경유 없이 **본인 세션 JWT**로 직접 수행한다.
*   **인라인 액션 카드 = 기존 설계 조각 재사용**. 대화 흐름 안에 들어가는 카드는 신규 컴포넌트가 아니라 `@omnihub/ui` 공유분이다: 기기 제어 위젯(§8 ICD 롤백 상태머신)·자동화 제안 수락/거절 카드(§2-1). chat 발 제어도 `device_state` 실시간 푸시(§3)로 동일 카드·관련 뷰와 양방향 동기화된다.
*   **관리(M*)·표 중심 작업은 chat 스파인 밖**. 대량/설정성 작업(공간·기기 할당·확장·세대·리포트)은 대화로 풀기 부적합하므로 **별도 `/admin/*` 전용 라우팅**(§11-1)에 둔다 — 웹 IA = "chat 홈 + 관리 라우팅" 하이브리드.
*   **홈 = 2-pane (chat 스파인 + 상시 기기 패널), 2026-06-20 확정**. 순수 대화형은 "조명 목록 좀 훑자" 같은 일상 동작에 발화를 강요해 피로하므로, 홈을 둘로 나눈다 — **한쪽 chat 스파인**(자연어 제어·인라인 액션 카드), **반대쪽 상시 기기/공간 패널**(공간 탭 + 기기 카드, 클릭으로 직접 제어). 두 pane은 **양방향 동기**: chat 발 제어가 패널 카드를 갱신하고(`device_state` §3), 패널 클릭 제어도 동일 §8 ICD 롤백 위젯을 거친다. "보고 클릭"과 "말하기"를 모두 1급으로 둔다. (**단말 성격별 분기** — 웹=2-pane chat 스파인+상시 기기 패널(개인 단말), 월패드(§2)=제어 풀 캔버스+chat 호출 드로어(공용·PIN 인증형); 가족/시스템 상태는 웹=셸 전역·`/admin`, 월패드=헤더·설정 모달로 분산.)
*   **기기 패널 표현 = 카드 그리드(MVP 출시), 평면도는 구현 이연(설계 ✅ §13)**. 패널의 1차 표현은 **공간 탭 + 역할별 기기 카드 그리드**(클릭 제어, 조밀·직접적)로 둔다. "아파트 평면도에 기기를 공간 배치로 표현"하는 안은 매력적이고 **이후 §13에서 설계가 ✅ 완결**됐으나(레이어드 렌더·기하 B·줌 드릴다운), ① 평면도 기하(방 폴리곤·기기 좌표) 데이터가 MVP 백엔드엔 아직 없고(`GET /api/spaces`={id,name}뿐, §5 — gateway.db v2 신설 필요), ② `/admin/spaces`(M3)에 배치 오서링 UI가 새로 필요하며, ③ 좁은 패널 폭(≥1024px의 ~42%)에서 전체 평면도는 개별 기기 핀이 과소(過小)해지는 부담이 있어 — **구현은 post-MVP로 이연**한다(MVP 출시 동결=그리드). §13 설계 방향은 "전체 평면도=방 선택 내비(상태 틴트·기기수 배지) → 방 상세=조작면(줌 평면도 핀 또는 그리드 폴백)"로 **개요 스케일과 조작 스케일을 분리**해 과소화를 회피하고, 오서링은 풀 CAD가 아닌 **평면도 이미지 업로드 + 기기 핀 드래그(기기별 x/y만 저장)**의 경량 온램프로 한다. 좌표 미설정 기기는 그리드로 graceful degrade. (범위·상태 정본=§11-9 원장, 상세=§13.)

#### 홈 2-pane 컴포넌트 분해 (항목 1 — ✅ 확정, 2026-06-20)

**컴포넌트 트리**:
```
HomePage  (2-pane 컨테이너 — 좌우 split)
├─ ChatPane  ← 중심 스파인 (좌, 주 ~58%)
│  ├─ MessageStream            대화 스트림(불변 히스토리)
│  │  ├─ MessageBubble         user/agent 텍스트(스트리밍 토큰 §3)
│  │  └─ InlineActionSlot      대화 인라인 액션 카드 자리
│  │     ├─ DeviceControlCard  = §8 ICD 롤백 위젯 (@omnihub/ui, controlled)
│  │     └─ SuggestionCard     자동화 제안 수락/거절 (§2-1)
│  └─ ChatInput                입력 + 전송(WS chat 송신 §3)
└─ DevicePane  ← 상시 기기 패널 (우, ~42%, 드래그 리사이즈·접기 가능)
   ├─ SpaceTabs                공간 탭 (GET /api/spaces)
   └─ DeviceGrid               기기 카드 그리드 (GET /api/devices, 공간 필터)
      └─ DeviceCard            = §8 ICD 롤백 위젯 (역할별 렌더 §5)
```
*   **레이아웃 기본값**: chat 좌측(주, ~58%)·기기 패널 우측(~42%), 사용자 드래그 리사이즈, 패널 접기 가능. chat이 중심 스파인이라 좌·더 넓게(보조 chat을 우측에 두는 Copilot/Linear과 반대).
*   **상태 소유 모델 = 전역 스토어 + 위젯 controlled (A, 확정)**. 같은 기기가 인라인 카드·패널 카드·스크롤백 등 N곳에 동시 렌더되므로, §8 상태머신·값을 **단일 전역 스토어**가 `node_id:ep:attribute` 복합키로 소유한다. 각 키 = `confirmed`(마지막 `device_state` §3)·`optimistic`(조작 직후 선반영)·`prevValue`(롤백 타깃) + 상태(IDLE/PENDING/ROLLBACK)·타임아웃 핸들. **키는 attribute 단위, 카드는 device/endpoint 단위** — 디밍 조명 카드 1개 = `onOff`+`level` 두 키를 집약 렌더(pending도 attribute별). **§8 위젯은 상태를 직접 소유하지 않고**(controlled) 스토어 상태를 받아 그리며 조작은 의도(intent)만 방출 → 같은 키를 보는 모든 카드가 동시에 PENDING/롤백을 표시한다.
*   **항목 3 연쇄(의식적 확정)**: 위 controlled 모델에 따라 **스토어 인스턴스는 웹 앱이 소유**하고, `@omnihub/ui`의 §8 위젯은 **dumb/controlled 컴포넌트(state in / intent out)**로 export한다(위젯 내장 싱글톤 스토어 안(B) 폐기). **단 §8 상태머신 로직 자체(낙관·롤백·타임아웃)는 `@omnihub/ui`의 headless 스토어 팩토리로 공유**하고 각 앱이 인스턴스화해 자기 WS·셸에 배선한다(항목3 R1 — *로직 공유 / 인스턴스 앱 소유*, 재구현 아님). 항목 3 패키지 경계 설계는 이 결정을 전제로 한다.
*   **② 두 동기 경로 명시 (확정)**. "양방향 동기"는 단일 메커니즘이 아니라 두 경로다. **(가) 직접 조작**(패널 카드 클릭·인라인 카드 토글) = 클라 optimistic 순간 있음 → §8 PENDING(선반영)→타임아웃/롤백 가동. **(나) 자연어 명령**("거실 불 꺼줘") = 클라가 의도 파싱 안 하므로 **optimistic 순간 없음** → 카드 `IDLE` 유지, 진행 표시는 **chat 스트리밍 인디케이터("에이전트 작업 중…")**에 귀속, 실제 값 변경은 agent 실행 후 `device_state`(§3) 도착 시 `confirmed` 갱신으로 eventual 반영. 분해는 두 경로를 별개로 다룬다(§8 머신은 (가)에만 적용).
*   **③ 스크롤백 인라인 카드 = live-bound (확정)**. 인라인 카드도 동일 controlled 위젯이라 같은 스토어 키를 구독한다 → 과거 발화의 카드도 이후 `device_state`로 갱신된다("같은 기기는 어디서 보든 같은 상태"를 스크롤백까지 보장). 불변 텍스트 히스토리 안에서 액션 카드만 live 상태를 반영(frozen snapshot 안 폐기). A(단일 스토어)의 일관된 귀결.

### 6-b) 본인 계정·보안 self-service (`/profile`, U12 — 2026-06-20 확정)
거주자 본인의 계정 자격(비밀번호·MFA·Passkey·PIN)을 `/profile`의 **계정·보안 섹션**에서 self-service로 관리한다. §11-3 "계정 라이프사이클=aib-auth 도메인" 원칙을 지켜 **웹은 진입 UI만 제공하고 로직은 aib-auth에 위임**한다(M6/7 프로필 위임과 동일 패턴):
*   **계정 자격 전부 Browser SDK 메서드로 위임 확정(2026-06-21 SDK 확인)** — Gateway 엔드포인트 불요:
    | 기능 | Browser SDK 메서드 |
    |---|---|
    | 비밀번호 변경 | `changePassword({currentPassword, newPassword})` |
    | **PIN 등록/수정** | **`setPin({currentPassword, newPin})`** → `PUT /auth/me/pin`(주 암호 인증 + 4~6자리, 브루트포스 잠금 해제) |
    | MFA 설정/해제/상태 | `setupMFAInitiate/Verify` · `disableMFA` · `getMFAStatus` |
    | Passkey 등록/삭제 | `passkeyRegisterInitiate/Verify` · `deletePasskey` |
*   **PIN의 의의**: 월패드 chat 발화자 식별(§2.9)·§9-A 민감정보 잠금해제에 쓰이며 aib-auth가 검증(`IssuePinToken`). **PIN 미등록자는 월패드 chat·민감정보 해제 불가** → setup/온보딩 시 PIN 등록 유도(§11-12 마법사 스텝5). (PIN-set forward-spec 해소 — SDK `setPin` 직사용.)
*   **Passkey 등록 UI(§6 미결)**도 SDK `passkeyRegisterInitiate/Verify`로 backed → 본 섹션에 귀속(항목4).
*   **범위 = 본인 자격만**(self). 비밀번호·PIN 등 자격은 admin도 타인 것을 설정하지 않는다(M6/7 caregiver는 profileData 한정 — 자격≠프로필). 의존 구성원(아동) 자격 대리설정이 필요하면 별도 항목(현재 미설계).

### 7) 라우팅·셸 골격 (2026-06-20 확정)
chat 중심 + 2-pane 홈이 확정되면서 셸은 **얇은 상단 내비**로 정한다 — 홈이 이미 좌우 2-pane이라 좌측 사이드바를 더하면 3열이 되어 chat·패널이 모두 비좁아지기 때문이다.

**반응형 범위 = 데스크톱 고정(≥1024px), 2026-06-20 확정**. 개인 모바일은 별도 Capacitor 앱(§12)이 전담하고 프론트는 최하위 우선순위(CLAUDE.md)이므로, 웹은 **가로 1024px 이상 데스크톱 전용**으로 둔다(2-pane 홈·상단 내비가 가로 폭 전제). 그 미만 해상도는 레이아웃 비보장 — 폰 사용자는 모바일 앱으로 유도한다(폰 리플로우는 §12 모바일 앱과 중복 투자라 배제). 단일 SPA 시절의 `@media` 리플로우 미적용은 월패드(§2-2)와 동일.

**진입·호스팅 (Tyk `/` 디스패처 — 2026-06-22 확정, 정본 `svc-gateway.md` "Tyk Ingress 라우팅 토폴로지")**: Tyk `/`(keyless)는 `web` 정적 컨테이너로 가고, `web`는 **얇은 진입 디스패처**다(§1 "단말=3종 별도 빌드, 런타임 분기 아님" 캐논과 정합). 역할: **(a) 폰 브라우저 → "앱 설치/열기" 인터스티셜**(딥링크/스토어, 위 폰→모바일 유도), **(b) 그 외 → 본 웹 빌드**(아래 라우트 트리, `try_files $uri /index.html` 히스토리 폴백). **월패드(#1)는 별도 빌드라 `/wallpad/` 명시 진입**(UA 스니핑 아님 — 고정 키오스크 정체는 명시가 견고), web 컨테이너가 같이 호스팅. **모바일(#3)은 `/`를 셸로 로드 안 함**(Capacitor 로컬 번들, `/api/*`·`/idp/*`만 호출). 백엔드 경로는 `/api/*`(gateway)·`/idp/*`(aib-auth)로 disjoint라 본 클라 라우트(`/admin/*` 등)와 무충돌. 프론트 최하위 우선순위·빌드 미존재 → 현 단계는 진입 계약 + placeholder index만.

**라우트 트리** (전용 라우팅, scope 게이팅 — 위 `/` 웹 빌드 하위):
```
/login                     비인증 — aib-auth Browser SDK OAuth 로그인/리다이렉트
/setup                     first-run 전용 — GET /api/setup/status 미구성 시만(M1)

(인증 셸 — omnihub:resident 필수, 결여 세션은 진입 자체 403 §2-1단계)
  /                        ★ chat 홈 = 2-pane (chat 스파인 + 상시 기기 패널)  [U1~U3·U11]
  /automation              자동화 규칙 전체 보기·편집 (단건은 chat, 전체 관리는 라우트)  [U4·U5]
  /profile                 본인 프로필·민감정보(§9-B Revealed)·메신저 ID self-assert·계정·보안(비밀번호·MFA·Passkey·PIN, aib-auth 위임)  [U6·U7·U12]

  (관리 — admin:* 게이트, 표/폼 중심)
  /admin/household         주소·타임존  [M2]
  /admin/spaces            공간 CRUD (삭제=critical)  [M3]
  /admin/devices           기기 할당·삭제  [M4]
  /admin/members           구성원 프로필·온보딩  [M6·M7]
  /admin/extensions        확장 서비스 설정 (§11-5)  [M9]
  /admin/system            시스템 상태·진단(admin 상세, read-only) — 코어 서비스 헬스·확장 actual/config_version·S2S client 목록(M8)·내 WS 상태
```

**상단 내비**: `홈 | 자동화 | 프로필` + `관리▾`(admin:* 보유 시만 노출, 하위 admin 라우트 드롭다운 — household·spaces·devices·members·extensions·system) + 우측에 **서비스 헬스 pill(overall, 거주자 가시)·WS 연결상태 인디케이터·계정 메뉴**. U8 날씨=홈 헤더, U9 미할당 배지·U10 커미셔닝 토스트=셸 전역 WS 소비.

**⌘K 커맨드 팔레트 (2026-06-20 확정)**: 셸 전역 단축키. **chat과 역할 분담** — 팔레트=*정밀·결정적(deterministic)* 명령(라우트 점프·특정 기기 즉시 토글·설정 점프, LLM 미경유 즉시 실행), chat=*자연어·모호/복합 의도*(LLM 경유 대화). 명령 레지스트리 + 퍼지 검색은 `@omnihub/ui` 공유 컴포넌트로 두어 월패드/모바일이 선택적 재사용한다. (scope 게이팅 동일 — 팔레트가 노출하는 명령도 보유 scope로 필터.)

**전역 WS 이벤트 레인 (2026-06-20 확정)**: native push 미도입(§12-4)이라 웹 in-app 알림이 유일한 실시간 창구이므로, **셸이 단일 `/ws` 연결을 소유·관리**하고(라우트별 재연결·재핸드셰이크 낭비 방지) 수신 이벤트를 라우트/컴포넌트로 분배한다. 알림성 이벤트는 **셸 전역 토스트 레인**(우상단 토스트 + 종 아이콘에 누적 이력)으로 통합 표출한다 — 라우트를 떠나도 알림이 보존된다. 이벤트별 처리: `automation_suggestion`→수락/거절 카드, `commissioning_result`→성공/실패 토스트, `unassigned_changed`→미할당 배지(U9), `device_state`→홈 2-pane 양방향 동기(§11-6), `extensions_changed`→확장 설정 화면 동기(§11-5). 주기 재인증(§3, ~15분 OTT)도 셸이 단일 관리한다.

**시스템 상태·헬스 이원화 (2026-06-20 확정 — M8 흡수 포함)**: 코어 서비스 헬스는 `GET /api/health/services`(scope=**`omnihub:resident`**, "거주자 상태판")가 정본 — `{ services: {agent,matter,scheduler,gateway,ext-tools,…: bool}, overall: "healthy"|"degraded"|"down" }`(롤업: 필수 3종 agent·matter·scheduler↓=down / 그 외↓=degraded). resident scope 의도를 살려 **이원화**한다:
*   **셸 헬스 pill(거주자 가시)**: 상단 내비 우측 overall 상태 pill(healthy/degraded/down), 누구나 봄. 클릭 시 서비스별 liveness 펼침.
*   **`/admin/system`(admin 전용 상세, read-only)**: 서비스별 liveness 표 + **crash-loop 텔레메트리(재시작 횟수·마지막 실패·thrashing 배지 — 코어+확장 통합, 설계 확정 2026-06-24 · **백엔드 구현 완료 2026-06-25**, 프론트 표현 잔여)** + 확장 actual/`config_version`(§11-5 `GET /api/extensions`·WS `extensions_changed` 구독) + **S2S client 목록(M8 — gateway+웰패드 1대, secret 비노출 §11-4)** + 내 WS 연결상태. 쓰기 없음(순수 진단). **재시작 텔레메트리 출처 = Docker `RestartCount` (Supervisor read-only inspect → on-demand `GetContainerStatus` RPC → Gateway, 상시 채널·신규 Redis 키 없음, `ipc-contracts.md §8.3`)** — liveness(up/down)는 헬스 pill(resident)이 이미 커버, "thrashing vs 깨끗한 다운" 구분만 여기 admin 상세로 가산. **백엔드 API(구현 완료) = `GET /api/admin/system/containers`**(admin:*) → `{supervisor_reachable, containers:[{name,restart_count,last_exit_code,last_failed_at,state,crash_loop}]}`. `crash_loop=state=="restarting"`(지금 backoff 재시작 중) · `supervisor_reachable:false`면 "Supervisor down" 렌더(watch-the-watcher).

**게이팅 원칙**: ① resident 결여=셸 진입 403, ② admin:* 결여=`관리▾`·`/admin/*` 미마운트, ③ critical은 라우트 진입이 아니라 **액션 시점 5분 승격**(공간/기기 삭제·확장 remove·게스트 PIN — `/auth/token/elevate` PASSWORD/MFA/PASSKEY, PIN 불가).

### 8) 디자인 언어 — 하이브리드 (단일 토큰 + 표면 분기, 2026-06-20 확정)
디자인 **토큰(색·타이포·간격·모션)은 `@omnihub/ui` 한 벌로 공유**해 3종 브랜드 일관성을 지키되, **표면(surface) 처리만 맥락별로 분기**한다:
*   **chat 홈(2-pane)** = 월패드(§2)와 동형의 **글래스모피즘 표면**(반투명·블러) — 프리미엄 스마트 컨트롤룸 정서.
*   **`/admin/*` 관리 화면** = **솔리드 고대비·고밀도 표면** — 공간 CRUD·기기 할당·확장 설정 등 표/폼이 조밀해, 글래스의 반투명·블러가 데이터 가독성과 충돌하므로 불투명 표면으로 처리한다.
*   토큰을 둘로 가르지 않으므로(순수 웹 전용 톤 배제) 유지비를 낮추고, 글래스 일괄 적용(순수 공유) 대비 관리 표 가독성을 확보하는 절충이다.

**토큰 아키텍처 (확정 2026-06-24) — 2계층 semantic + 스코프 override + 순수 CSS 배포**

§8 "토큰 한 벌 + 표면 분기"의 구현 형태를 다음으로 확정한다. 3축 결정:

*   **① 계층 = 2계층(primitive → semantic)**. `primitive`=원색/원시값 팔레트(`--blue-500`·`--gray-900`·`--space-1..8`·`--font-…`), `semantic`=의미 토큰(`--color-accent`·`--surface-bg`·`--text-primary`·`--radius-card`)이 primitive를 참조. **컴포넌트는 semantic만 참조**(primitive 직접 참조 금지). 근거: 표면 분기가 **semantic 레이어 스코프 override 한 곳**으로 떨어져 §8과 정확히 일치. flat 단일계층(표면 분기 시 전체 포크·override 산재로 글래스/솔리드 동일 페이지 공존에 부적합)과 3계층 component 토큰(단일세대·3클라이언트엔 과설계)은 배제.
*   **② 변형 메커니즘 = 클래스/`data-*` 스코프 override**(CSS 캐스케이드). `.surface-glass{…semantic override…}`·`.surface-solid{…}`를 컨테이너에 부여 → **런타임 전환·중첩 가능**(chat 글래스와 `/admin` 솔리드가 같은 셸에 공존하므로 필수). 빌드타임 테마 분리 번들(런타임 전환 불가)·`prefers-color-scheme` 단독(표면별 override 불가)은 배제. 다크/라이트 등 추가 테마도 동일 스코프 메커니즘(`[data-theme=…]`)으로 확장.
*   **③ 배포 = 순수 CSS 파일**(`@omnihub/ui/styles/*.css` import, Vanilla CSS 스택 §189 정합). 빌드 도구 0·**Capacitor 오프라인 번들 정적 동봉**(런타임 fetch 불가 제약 충족 — `device-canon` 아이콘 §164와 동일 전략). Style Dictionary(JSON SoT→CSS+TS 생성, 타입안전·멀티포맷)는 토큰이 커지거나 타입안전이 필요해질 때의 **후속 업그레이드**로 보류, CSS-in-JS는 스택상 배제.

구조:
```
@omnihub/ui/styles/
  primitives.css   :root { --blue-500; --gray-900; --space-1..8; --font-… }
  semantic.css     :root { --color-accent; --surface-bg; --text-primary; --radius-card }
  surfaces.css     .surface-glass{…override semantic…}  .surface-solid{…}
  themes.css       [data-theme=dark]{…}  (선택·후속)
```

→ UI 변경 용이성은 이 토큰 아키텍처 + **MSW v2 백엔드-독립 반복**(§6·§197) + **`@omnihub/ui` controlled 컴포넌트 경계**(§1·항목3)의 조합으로 달성한다. 토큰 1개 변경이 3종 클라이언트에 일관 전파되고, 표면/테마 교체는 스코프 변수 override 한 곳으로 떨어진다.

### 9) 범위·상태 원장 (scope ledger — 정본, 2026-06-21)

> **이 표가 전 문서의 범위·상태 정본이다.** 다른 절의 "MVP/post-MVP" 표기는 모두 여기를 가리킨다. 두 축은 독립이다(상단 표기 규약 참조): **설계**(✅ 완결 / ⬜ 미착수) ≠ **구현 범위**(MVP / post-MVP 이연).

| 항목 | 설계 | 구현 범위 | 정본 위치 |
|---|---|---|---|
| 홈 2-pane 컴포넌트 분해(트리·레이아웃·상태 소유 A·두 동기 경로·live-bound 카드) | ✅ | **MVP** | §11-6 |
| `/admin/*` 개별 화면(M2 household·M3 spaces·M4 devices·M9 extensions·M6/M7 members·`/admin/system`(M8)·헬스 pill) | ✅ | **MVP** | §11-10 |
| `@omnihub/ui` 공유 패키지 경계(단일+서브패스, R1·R2, A/B/C) | ✅ | **MVP** | §11-11 |
| `/setup` first-run 마법사(6-스텝, 전부 SDK/기존 API-backed) | ✅ | **MVP** | §11-12 |
| 기기 표현 — **카드 그리드** | ✅ | **MVP** | §11-6·§5 |
| **평면도 공간배치**(레이어드 렌더·기하 B·줌 드릴다운·핀=아이콘+글로우+라벨·gateway.db v2·오서링·아이콘 canon·템플릿) — 월패드 1차 타깃 | ✅ | **post-MVP**(이연) | §13 |

*   **MVP 웹 설계는 닫혔다**: 코드 착수 전 4개 후속 항목(2-pane 분해·`/admin/*`·`@omnihub/ui`·`/setup`)이 모두 ✅. 백엔드 forward-spec ledger는 별도 백엔드 트랙 이관(§11-10 말미).
*   **평면도 = 설계 ✅ 완결, 구현만 post-MVP 이연**(§13 전체 + §13-6 forward-spec 확정). MVP 출시는 카드 그리드로 동결하고 평면도는 순수 enhancement(미설정 세대=그리드 폴백). **설계가 끝났으므로 화면·계약은 §13 기준으로 구현·시각화 가능** — "post-MVP"가 곧 "미설계/범위 밖"이 아니다. **잔여 = 구현 트랙뿐**(gateway.db v2 마이그레이션·오서링 UI·`icon` 배선+SVG 자산·템플릿 SVG/zones.json 제작).
*   **M10 리포트(`/admin/reports`) = 범위 제거(2026-06-24)**: 백킹 서비스인 job-proxy(D13)가 **현재 작업 예정 없음**이라 화면을 원장에서 제거한다. D13 백엔드 설계 자체는 "설계 유지·운영 차기"로 별도 존속(DESIGN.md:746·748·`svc-ext-tools.md §10.4`). job-proxy가 로드맵에 오르면 그때 `/admin/reports` 화면을 신설·설계한다. **이로써 `/admin/*`는 M2~M9 전부 설계 ✅로 닫히고, 프론트 미설계(⬜) 항목 0.**

### 10) `/admin/*` 화면 사양 (항목 2 — ✅ 2026-06-20 확정, M2~M9 전건)

**공통 admin 화면 패턴 (✅ 확정)**:
*   **레이아웃**: `관리▾` 드롭다운 진입, **전폭 콘텐츠 페이지 + 솔리드 고대비·고밀도 표면**(§11-8). admin 전용 사이드바 없음.
*   **표준 해부**: `PageHeader`(제목 + 1차 액션 버튼) + `DataTable`(열 + 행별 액션) + 표준 빈 상태/로딩 스켈레톤/에러 배너.
*   **① 생성·편집 = 모달 다이얼로그**(작은 폼). 단 **extensions(env 다수·검증)는 전폭 상세 패널 예외**.
*   **② 변경 후 피드백 = 성공 시 재조회(refetch) / WS 구동**. admin CRUD는 저빈도·정확성 우선이라 권위적 재조회. extensions는 WS `extensions_changed`가 구동(수동 refetch 불요). 홈 §8 ICD 낙관/롤백 머신은 기기 *제어* 전용 — admin CRUD 미적용.
*   **③ 파괴적·critical 액션**: 확인 다이얼로그 → 호출 → 백엔드 `403 critical-required` 시 **전역 인터셉터(§11-1)**가 승격 모달·원요청 재개. 각 화면은 승격 미구현(호출만). critical 지점=M3 공간삭제·M4 기기삭제/게스트PIN·M9 remove. (M4 커미셔닝은 2026-06-22 resident 하향 — critical 아님, auth.md §2.5.)

**A층 화면별 사양**(계약 확정·코드 구현됨):

**✅ M2 household (`/admin/household`) — singleton-config 화면** (2026-06-20 확정). 컬렉션이 아니라 **인라인 설정 폼 페이지**(표·모달 없음). household 모델은 **bootstrap(M1 setup)이 초기 설정**하고 본 화면에서 **수정**한다.
*   **household 모델 확장(forward-spec)**: DESIGN D19 household `{household_name, address, timezone}`(household_name 기존) → **`lat`·`lon`·`locale` 3필드 추가**. (PUT 핸들러는 현재 address·timezone만 수용 → household_name·locale도 수용 필요.) 정본=DESIGN D19 §3·§5(2026-06-21 이관).
    | 필드 | 입력 | 설명 |
    |---|---|---|
    | `household_name` | 텍스트 | 세대 이름("우리집") — UI 인사·알림 발신자명·agent 호칭. |
    | `address` | 텍스트 | Kakao 지오코딩 소스(`state:home:household.address`). 날씨(U8)·presence 의존. |
    | `lat`/`lon` | **파생·read-only** | 주소 저장 시 **백엔드가 Kakao로 파생·캐시**. 폼 입력 아님(표시만). 날씨·일출/일몰 자동화·presence가 소비. |
    | `timezone` | IANA select(기본 `Asia/Seoul`) | 스케줄러 자동화 시각 기준. |
    | `locale` | select `ko`/`en` | 세대 기본 언어 — UI·agent 응답·알림 템플릿(멤버별 override 추후). |
*   **Read(prefill)**: ✅ **`GET /api/household` 구현 완료(2026-06-22)** — `handleHouseholdGet`(resident), 확장 필드 전체+파생 lat/lon 반환(빈 세대=`{}`). 주소 PUT 시 Kakao 주소검색으로 lat/lon 서버 파생(선택지 A, best-effort·키부재 degrade). 정본 svc-gateway §86·§279·DESIGN §26.
*   **Write**: `PUT /api/household`(resident, **not critical**) — `household_name·address·timezone·locale` 수용, **lat/lon은 서버 파생(클라 미수용)**. 백엔드 검증("최소 1개")은 확장 필드 기준으로 갱신. 성공 토스트 + refetch(②).
*   **동시성**: `event:home:household_updated` 발행되나 WS 푸시 목록(§3) 미포함 → 단일 admin 편집 전제, refetch로 충분.

**✅ M3 spaces (`/admin/spaces`) — 컬렉션 화면**(list+모달 기준 케이스, 2026-06-20 확정).
*   **Read** `GET /api/spaces`→`[{id,name}]`(resident). **표 열**: `이름` · **`기기 수`**(파생 — `GET /api/devices` assigned 중 `space_id` 매칭 카운트) · 행 액션 `편집`·`삭제`.
*   **생성** "+ 공간 추가" 모달 — 입력 **`name`만**. **`id`는 백엔드가 생성**(불투명 `space-<uuid>`, 자동화·기기가 `space_id` 참조하므로 이름 변경에도 안정). `POST /api/spaces` (요청 바디 `{name}`) → `{id}` 반환(resident). ✅ **구현 완료(2026-06-22, 갭B)**: 바디 `{name}`만 수용·서버 uuid 생성·클라 id 무시·append-only(중복 이름 허용). 정본 DESIGN §26.
*   **편집** 모달, `name`만(`PUT /api/spaces/{id}`{name}, `id` 불변, resident).
*   **삭제(critical)** 확인 다이얼로그에 **cascade 경고 필수**: "이 공간의 **N개 기기가 미할당으로 전환**"(삭제 아님 — `DeleteSpaceTx` db.go:330이 `space_id=''` 리셋, 기기 생존). → `DELETE /api/spaces/{id}` → `403 critical-required` → 전역 인터셉터(§11-1) 승격·재개.
*   **검증** `name` 필수. **동시성** `event:home:profile_updated` 발행·WS §3 미포함 → refetch(②).
*   **bootstrap 초기 등록(2026-06-20 확정)**: 공간 초기 등록은 **household와 동격으로 first-run setup 마법사(M1)에 포함**한다(`POST /api/spaces`, DESIGN.md D19 setup 흐름). 즉 household·공간 모두 **bootstrap이 초기 구성**하고 이후 `/admin/household`·`/admin/spaces`에서 **수정**하는 동일 패턴. setup 마법사 화면 흐름은 §11-12에서 설계.

**✅ M4 devices (`/admin/devices`) — 2-섹션 컬렉션 화면**(2026-06-20 확정). **커미셔닝(기기 추가)은 모바일 앱 전담(§12-3)**, admin 웹은 **할당·편집·삭제만**. 미할당은 WS(`unassigned_changed` U9·`commissioning_result` U10)로 등장. 모델(proto): 노드=`NodeInfo`(vendor/product)+복수 `NodeEndpoint`(ep별 `device_type`+`clusters`).
*   **① 미할당 섹션(per-node)**: 행=노드(NodeInfo + ep별 canon ko 타입·역할 미리보기 §5). `[할당]` 모달 = 노드의 **할당 가능 ep 열거**, 각 ep `label`+`space` 입력 → ep별 `PUT /api/devices/{node_id}/{ep}`(device_type 서버 스냅샷). 단일 ep 축약, **infra(RootNode/Aggregator) ep 제외**(§5). resident.
*   **② 할당됨 섹션(per-endpoint, node로 그룹)**: NodeInfo 헤더 + ep 행(다엔드포인트 가독성, 단일 ep=단일 행). 열 `label`·`타입`(canon ko §5)·**`역할` 배지**(target/controller/sensor 파생; infra 미표시)·`공간`·`[편집][삭제]`. **편집 모달** `label`+`space` 재-PUT(resident).
*   **③ 삭제(critical, per-NODE)**: ⚠️ 할당/편집은 ep 단위지만 삭제는 **node 전체** — `DELETE /api/devices/{node_id}`→`MatterService.RemoveNode`(물리 기기 패브릭 영구 제거, 전 ep 소멸). 확인 다이얼로그 "**기기 전체(모든 엔드포인트) Matter 패브릭 영구 제거 — 복구 불가**" → `403 critical-required` → 인터셉터(§11-1) 승격·재개.
*   **동시성**: 할당/삭제 후 refetch(②) + WS `device_state`/`unassigned_changed` 보강. M3 "기기 수"가 `space_id` 참조.

**✅ M9 extensions (`/admin/extensions`) — master-detail 상세 패널**(공통패턴 ① 예외, 2026-06-20 확정).
*   **마스터 목록**: `GET /api/extensions`(resident, `sys:extensions` 1-hop) → 행: 이름·**상태 배지**(running/stopped/validated/validation_failed)·`config_version`. `[+ 확장 추가]`=URL로 추가(아래).
*   **확장 추가(URL + 프리뷰, A 확정)**: 외부 **공개 카탈로그 사이트(향후 개발·제공)** = *발견(discovery) UI*. 사용자가 엔트리 URL을 OmniHub admin "확장 추가"에 입력 → OmniHub가 fetch·파싱 → **프리뷰**(manifest 능력·요구 `env_schema`·요구 자원·image) 확인 → `AddCatalogEntry`. **외부 사이트 API와 비결합**(decouple). 보안=이미지 allowlist(§6)+Supervisor 정적검증(image pull·필수 env·manifest·자원), **벤더 서명 생략**(D1·Greenfield — 추후 재검토). ⚠️ `AddCatalogEntry` REST·카탈로그 파일 규격=forward-spec(아래 ledger).
*   **상세 — 정보**: `GET /api/extensions/{name}` → description + **권한 매니페스트 비-게이팅 표시**(tools/context/events, 정보성·consent 없음).
*   **상세 — config 폼**: **`env_schema` 스키마 구동**(키·표시명·설명·필수). 전체 셋·빈값=미적용·**마스킹 없음**(secret 플래그 부재). `PUT /{name}/config` → `validated`/`validation_failed`+`validation_msg`+`config_version`++. resident.
*   **상세 — 라이프사이클**: enable/disable(resident, **enable은 `validated` 전제**). **remove=critical**: "deprovision — env·관리볼륨 영구 삭제" → `DELETE /api/extensions/{name}` → 인터셉터(§11-1) 승격·재개.
*   **상태·동시성**: desired↔actual(running/stopped)·`config_version`·`validation_msg` 표시. **WS `extensions_changed` 구동**(refetch 불요), `removed:true`→목록 제거.

**✅ M6/M7 members·온보딩 (`/admin/members`, admin:*) — 전원 프로필 관리 + 멤버십**(2026-06-20 확정, B). 프로필 데이터·계정은 **aib-auth에 위임**(자체 폼 발명 안 함).
*   **접근 모델(B, §9 정합)**: admin:* = **전 세대원 profileData(🔴 민감 포함) 열람·편집**(단일세대 caregiver). 비-admin 거주자=본인만(self-service `/profile` U6). 공용 월패드는 admin:* 구조적 제외(§9-A 불변식) → 충돌 없음.
*   **M6 로스터·프로필 편집**: 전 세대원 행(이름·가족역할·연령대·주거공간·멤버십 상태) → 선택 시 5레이어 폼(member-profiles.md §2: 신체·관계·생활·선호·건강안전). 🔴 민감 필드 편집 시 확인 인터랙션. **본인 프로필=aib-auth Browser SDK(자기 세션)**, **admin 타 세대원=Gateway가 admin:* 게이트 통과 후 자체 S2S로 `/internal/users/{id}/profile` PUT(B3) 호출 + write-through 미러**(`auth.md §2.9 B3`·svc-gateway.md 구성원 프로필 — Gateway S2S는 `/admin/*` 호출 불가).
*   **M7 온보딩**: 신규 세대원 등록=**aib-auth Browser SDK 등록 흐름** + 거주자 role/group 멤버십 할당(`omnihub:resident` autoGrant) + 제거. 계정 라이프사이클(가입·PW·MFA)=aib-auth 도메인(웹 미담당, §11-3). "등록자 전원=거주자"는 admin이 온보딩을 통제하기에 성립.
*   **✅ M7 계정 생명주기 — reset-password · status · delete (2026-06-25 확정, 우선순위순)**. 세 op 전부 **aib-auth Browser SDK 직접 호출**(admin:* 세션) — aib-auth `/admin/*`는 service 토큰을 거부(aud/typ)하므로 **Gateway S2S 불가·백엔드 신설 0**, `createUser`와 동일 경로(§11-12). 네 동사 구분: **비밀번호 재설정**(자격 복구) / **상태 INACTIVE**(계정 비활성·가역) / **멤버십 제거**(resident role/group 해제·계정 유지, M7 온보딩 위) / **delete**(영구 익명화·비가역).
    1.  **비밀번호 재설정** — `admin.resetUserPassword(userId, newPassword)`(`PATCH /admin/users/{id}/reset-password`, `new_password` min 8). 메일 인프라 없는 단일세대에서 세대원 비번 분실·잠긴 계정 복구의 **유일 경로**. admin이 임시 비번을 지정→가족에 직접 핸드오프(`createUser` 임시비번과 동형, §11-12)→세대원이 `/profile`(U12)에서 본인 변경. ⚠️ **대상자 전 세션 폐기**(재로그인 강제) — 따라서 **본인 비번은 이 경로 금지**(자기 로그아웃 footgun), 본인은 `/profile` `changePassword` 사용. UI는 본인 행에 본 액션 비노출.
    2.  **계정 상태 전환** — `admin.updateUserStatus(userId, status)`(`PATCH /admin/users/{id}/status`, enum `ACTIVE|INACTIVE|SUSPENDED`). M6 로스터 행 액션. 용례: 떠난 가족·장기 부재=INACTIVE(로그인 차단·가역), 보안 정지=SUSPENDED. 🔒 **웹 가드(load-bearing)**: **본인·마지막 admin을 INACTIVE/SUSPENDED로 전환 비활성**(세대 lockout 방지) — aib-auth는 status에 last-admin 가드가 **없으므로**(delete만 보호) 웹이 1차 방어선.
    3.  **계정 삭제** — `admin.deleteUser(userId)`(`DELETE /admin/users/{id}`, soft delete=익명화: email→`deleted-{id}@deleted`·status=`DELETED`·UserRole/UserGroup/Passkey 행 제거). **비가역** → UI는 명시적 확인 + **클라이언트 측 step-up**(웹이 버튼 활성화 전 `/auth/token/elevate` PASSWORD/MFA/PASSKEY 요구). ⚠️ **이 step-up은 클라이언트 자율 advisory이지 `omnihub:critical`(§2.5)이 아니다** — 본 op은 browser→aib-auth `/admin/*` 직접이라 Gateway Tyk scope-gate를 **안 거치므로** critical 매트릭스에 등재 불가(DELETE 기기/공간과 달리 서버 강제점 부재). **실 서버 보장 = aib-auth 마지막 `__admin__` 삭제 409 거부**(`db.go AnonymizeAdminSafe`) + 웹 self/last-admin 사전 비활성.
*   **로스터 필터(불변식)**: `admin.getUsers()`(`GET /admin/users`)는 **status=`DELETED` 행을 거르지 않는다**(aib-auth `ListUsers`는 WHERE 없는 전량 `Find`) → **M6 로스터·모든 멤버 선택 UI는 status ∈ {ACTIVE,INACTIVE,SUSPENDED}만 표시**(익명화 고스트 제외). 동일 규칙을 Gateway 프로필 미러/re-mirror에도 적용(아래 forward-spec).
*   **approve(가입 승인)=범위 외**: `POST /admin/users/{id}/approve`는 **Enterprise approval 모드 전용**(웰컴 메일 발송). OmniHub는 `createUser`로 즉시 `ACTIVE` 생성이라 `PENDING_ADMIN` 흐름이 **발생하지 않음** → MVP 미사용(§11-3의 "enterprise면 PENDING_ADMIN 승인" 서술과 정합).
*   **forward-spec(B)**: `GET /api/member-profiles`(전원, admin:*) + `GET/PUT /api/member-profiles/{user_id}`(타인=admin:*, 본인=self) — Gateway가 scope 게이트 통과 후 자체 S2S로 aib-auth `/internal/users/{id}/profile` GET/PUT(B3) 호출(`/admin/*` 아님 — service 토큰 거부). 데이터는 Gateway가 `state:home:profiles`에 전원 집계 보유.
*   **bootstrap 초기 등록**: 세대원 등록도 household·공간과 동격으로 **first-run setup 마법사(M1)에 포함**(최초 관리자 생성 후 초기 세대원 등록). §11-12.

**B층 잔여**: 없음 — M2~M9 전건 설계 ✅. (M10 reports는 job-proxy 미예정으로 범위 제거, §11-9 원장.)

#### 백엔드 forward-spec 작업항목 — ✅ DESIGN.md 이관 완료 (2026-06-21)

본 웹 설계가 *발견·요구*한 백엔드 계약을 **DESIGN.md D19/D20로 이관 완료**. 정본=DESIGN.md(아래), 본 표는 추적용 인덱스:

*   ✅ **household 모델 확장(M2)** → **DESIGN D19 §3·§5**: `lat`·`lon`·`locale` 추가(household_name·address·timezone 기존). §3 스키마·§7 "필드 스키마 확정" 해소.
*   ✅ **`GET /api/household` 신설 + `PUT` 확장(M2)** → **DESIGN D19 §5 API 표**: GET(prefill, resident) 신설 + PUT에 household_name·locale 수용·address→lat/lon Kakao 서버 파생(§2).
*   ✅ **`POST /api/spaces` 서버 id 생성(M3)** → **DESIGN D19 §5**: `{name}`만 받고 서버가 불투명 id 생성·반환. ⚠️ **마법사 재진입 멱등 계약 동반**(append-only이므로): 스텝4는 GET→리스트→낱개 POST/DELETE(§11-12). 스텝5(`createUser`)도 동형(GET→신규만).
*   ✅ **bootstrap 초기화 범위(M1, M2·M3·M6/7)** → **DESIGN D19 §4 마법사**: household·공간·세대원(admin.createUser ⑤) 초기 등록.
*   ✅ **확장 카탈로그 추가 메커니즘(M9, URL+프리뷰)** → **DESIGN D20**: 카탈로그 파일 규격 + `AddCatalogEntry` REST + 이미지 allowlist·정적검증(서명 생략).
*   ✅ **member-profiles/온보딩 REST(M6·M7, B caregiver)** → **DESIGN D19 §5·§7**: `GET /api/member-profiles`(전원, admin:*) + `GET/PUT /{user_id}`(admin caregiver) — Gateway가 scope 게이트 통과 후 자체 S2S로 aib-auth `/internal/users/{id}/profile` GET/PUT(B3) 호출(`/admin/*` 아님 — service 토큰 거부). 세대원 등록=admin.createUser(Browser SDK 직접), 본인 자격=self-service.
*   ✅ **세대원 계정 생명주기 + 삭제 미러 정리(M7 reset-password·status·delete)** → **DESIGN D19 §5(API 표 `DELETE /api/member-profiles/{user_id}`)·§7(생명주기)**: 세 op=SDK 직접(Gateway 신규 0), 단 delete 후 `state:home:profiles[user_id]`·`presence_devices` 고아 정리만 Gateway `DELETE /api/member-profiles/{user_id}`(admin:*·멱등) 가산. backstop=re-mirror/로스터 status=`DELETED` 제외(저위험·자가치유). status=INACTIVE presence 무효화는 deferred(보조·저위험).
*   ✅ **본인 PIN-set(U12, §11-6-b)** — Gateway 불요(해소 2026-06-21): aib-auth Browser SDK `setPin`·`changePassword`·`setupMFA*`·`passkeyRegister*` 직지원. /profile 계정·보안은 추가 백엔드 0.

> 위 항목은 **DESIGN.md D19/D20가 정본**(2026-06-21 이관). frontend.md는 웹 화면 사양의 정본이고, 백엔드 계약은 DESIGN.md를 따른다.

### 11) `@omnihub/ui` 공유 패키지 경계 (항목 3 — ✅ 2026-06-20 확정)

3종 독립 코드베이스(§1)가 공유하는 `@omnihub/ui`의 **export 표면·경계 규칙**. 항목 1·2에서 굳은 controlled 위젯·스토어 전제 위에 확정(컴포넌트 내부는 재오픈 안 함).

**경계 규칙:**
*   **R1 — 스토어: 로직 공유 / 인스턴스 앱 소유**. §8 상태머신(낙관·롤백·타임아웃) **로직**은 headless 스토어 팩토리(`createDeviceStore`)로 공유, **인스턴스**는 각 앱이 생성·소유(자기 WS·셸 배선). *재구현 아님, 싱글톤 아님*(§11-6 항목3 연쇄 R1).
*   **R2 — 공유층 masking-agnostic**. 공유 컴포넌트(기기 카드·WS·프로필 뷰)는 **정책 해소된 데이터 수신 또는 raw 렌더만**, §9 마스킹 정책을 **내장하지 않는다**. 마스킹은 각 앱의 render/context 층에서 적용(월패드 A / 웹·모바일 B) → 단말별 분기 보존.

**패키징(C 확정)**: **단일 `@omnihub/ui` + 서브패스 export**(`/tokens`·`/devices`·`/ws`·`/chat`·`/palette`), 트리셰이킹으로 미사용분 제거. §1과 정합, 다중 패키지 안 폐기(단일 모노레포 3앱엔 릴리스 오버헤드 과함).

**export 표면 × 소비 주체:**
| export (서브패스) | 월패드 | 웹 | 모바일 |
|---|---|---|---|
| 디자인 토큰(`/tokens` — 색·타이포·간격·모션, §11-8) | ✓ | ✓ | ✓ |
| 기기 제어 위젯(`/devices` — §8 controlled UI) | ✓ | ✓ | ✓ |
| 기기 스토어 팩토리(`/devices` — §8 로직, R1·결정 A) | ✓ | ✓ | ✓ |
| canon/역할 헬퍼(`/devices` — §5 device_type→ko·cluster→role) | ✓ | ✓ | ✓ |
| WS 프로토콜 클라이언트(`/ws` — connect·핸드셰이크·~15m OTT·타입 파싱) | ✓ | ✓ | ✓(native push 미도입 §12-4) |
| 제안 카드(`/devices` 또는 `/chat` — §2-1 자동화 수락/거절) | ✓ | ✓ | ✓ |
| chat 프리미티브(`/chat` — stream·bubble·inline slot·input, 결정 B) | ✓ | ✓ | ✓ |
| ⌘K 팔레트(`/palette` — 셸+레지스트리+퍼지, §11-7) | 선택 | ✓ | 선택 |

**공유 안 함(앱 전용)**: 셸/레이아웃(월패드 제어 풀캔버스+chat 드로어·웹 2-pane+상단내비·모바일 Capacitor) · 라우팅 · `/admin/*`(웹) · **§9 마스킹·device-context 판정**(앱별 빌드) · 토스트 레인 UI(셸 §11-7) · 팔레트 **명령 정의**(앱별 라우트) · presence·커미셔닝 설정(모바일 §12).

**핵심 결정(2026-06-20)**: A=기기 스토어 **로직 공유**(headless 팩토리 + 앱 인스턴스, R1) · B=chat **프리미티브 공유 — 3종 확정**(웹·모바일·월패드; 모바일=개인 세션 chat·1급 개인비서, 월패드=PIN 위임 chat; 셸/인증/WS 앱 전용) · C=**단일 패키지 + 서브패스**.

### 12) `/setup` first-run 마법사 (항목 4 — M1, ✅ 2026-06-21 확정)

**진입 가드**: 앱 부팅 시 `GET /api/setup/status`(Gateway) 미구성 → `/setup` 강제, 구성 완료 → `/setup`은 `/login`(또는 `/`)로 리다이렉트. aib-auth 부트스트랩 여부=`AuthSetupClient.getStatus().bootstrapped`. 전 스텝 SDK/기존 API-backed(신규 백엔드 0 — 단 §11-10 ledger의 household 확장·spaces id 서버생성·member REST 전제).

**재개 판정 규칙 (2026-06-22 확정 — 세션 seam 명문화):** 마법사 재개는 **단일 `missing[]`이 아니라 세 입력의 합성**으로 판정한다. `GET /api/setup/status`의 `missing[]`은 `bootstrapped + address + spaceCount`만 인코딩하며 **"로그인 여부"를 담지 않는다**(엔드포인트 keyless). 스텝1 직후 종료하면 admin은 존재하나 토큰이 없어, 재시작 시 status는 `{configured:false, missing:[address,spaces]}`를 반환한다 — 이때 곧장 스텝3(authed `PUT /api/household`)로 점프하면 **401**이 난다.
*   **3입력**: ① Gateway `missing[]` ② **로컬 세션 유효성**(액세스 토큰 존재·미만료) ③ `AuthSetupClient.getStatus().bootstrapped`.
*   **판정 순서(우선)**:
    1. `missing`에 `admin` 포함 → **스텝1**(bootstrap, keyless).
    2. `admin` 부재 ∧ **세션 무효** → **스텝2**(로그인 강제). ⚠️ **불변식: `bootstrapped && 세션없음 → 강제 로그인`** — 어떤 `/api/*`(authed) 스텝도 유효 세션 없이 진입 금지.
    3. 세션 유효 ∧ `missing`에 `address` → **스텝3**.
    4. 세션 유효 ∧ `missing`에 `spaces` → **스텝4**.
    5. `missing` 공백(`configured:true`) → 스텝5·6은 동일 세션 tail로만(아래 "완료 경계" 참조), 이미 이연됐으면 `/`.
*   이 규칙은 §11-10 GAP A/B(prefill·reconcile) GET-우선 패턴의 전제다 — 각 컬렉션/폼 스텝은 진입 시 서버 상태를 먼저 GET해 prefill/리스트 렌더한다(맹목 재-POST 금지, 스텝3·4·5 상세는 해당 스텝 주석).

**완료 경계(확인됨, 의도)**: `configured`는 **`spaces>0`에서 true로 뒤집힌다 = 스텝5·6(세대원·PIN) 이전**. 일단 공간이 생기면 `/setup`은 `/`로 리다이렉트되고 세대원·PIN은 `/admin/members`·`/profile`에서만 도달한다. 즉 스텝5·6은 **동일 세션 내 tail**로만 마법사에서 수행되며, 중단 시 후속 화면으로 조용히 이연된다(설계상 skip 가능 — 스텝4·5 `필수`=skip 가능 표기와 정합).

**선형 마법사 스텝:**
| # | 스텝 | 메커니즘 | 필수 |
|---|---|---|---|
| 1 | **최초 관리자 생성** | `AuthSetupClient.bootstrap({admin:{email,password,name}})`(keyless). 거주자 role/group·S2S 클라이언트 등 seed=**SEED_FILE**(D19, 위저드 미입력) | ✅ |
| 2 | **세대 설정** | `PUT /api/household`(household_name·address·timezone·locale, address→lat/lon 서버 파생) | ✅ |
| 3 | **공간 등록** | `POST /api/spaces` (바디 `{name}`)→서버 id 반복 | 권장(≥1, skip 가능) |
| 4 | **세대원 등록** | `authClient.admin.createUser({email,name,password(임시),profileData})`(admin:* 세션, 메일 미발송·즉시 ACTIVE) + 거주자 role/group 멤버십 할당. 관리자 본인=이미 거주자 | skip 가능(M7서 추가) |
| 5 | **본인 보안(권장)** | `setPin({currentPassword,newPin})`(월패드 chat·§9-A 해제 전제) + `passkeyRegisterInitiate/Verify`(강인증) | skip 가능(/profile U12) |
| 6 | **완료** | → `/`(홈) 전환 | — |

*   **스텝4 방식(확정)**: 관리자가 세대원 계정을 **직접 생성**(admin.createUser, 임시 비번)하고, 세대원은 이후 `/profile`(U12)에서 본인 비밀번호·PIN·Passkey를 설정. 단일세대=가족 물리 동석이라 임시 비번 핸드오프 현실적, 메일 인프라 불요. **M7 런타임 온보딩도 동일 메커니즘**(admin.createUser + 멤버십).
*   **필수/skip**: 1·2 필수, 3 권장(≥1 공간), 4·5 skip 가능(나중에 `/admin/members`·`/profile`). 5(본인 PIN·Passkey)는 월패드 chat·강인증 전제라 **권장 프롬프트**.
*   **재진입 멱등 계약 (2026-06-22 확정 — 뒤로·재개 중복/덮어쓰기 차단)**: 각 스텝은 진입 시(신규/재개/뒤로 무관) **서버 상태를 먼저 GET**하고, 쓰기는 **현재 서버 목록 대비 낱개 diff**로 한다 — **"다음" 시 전체 재제출(맹목 재-POST) 금지**. 근거: `POST /api/spaces`·`admin.createUser`는 **append-only**(spaces=`db.go:253` INSERT, ON CONFLICT 없음 → 서버-id 전환 시 재호출=중복 공간; createUser=중복 email 에러).
    | 스텝 | 진입 시 GET | 쓰기 단위 | 재진입 시 |
    |---|---|---|---|
    | 3 세대(household) | `GET /api/household`(GAP A) → 폼 prefill | `PUT`(upsert·전체 치환) | prefill로 기존값 표시, 빈 폼 덮어쓰기 방지 |
    | 4 공간(spaces) | `GET /api/spaces` → 칩/리스트 렌더 | 추가=`POST {name}`·삭제=`DELETE /{id}`(낱개) | 이미 만든 공간 표시, 추가분만 POST |
    | 5 세대원(members) | `GET /api/member-profiles`(admin:*) → 리스트 | 추가=`admin.createUser`(신규 이메일만) | 이미 등록자 표시, 신규만 createUser |
    이는 §11-12 진입 가드 "GET-우선" 전제의 구체 계약이며, GAP A(`GET /api/household`)·GAP B(`POST /api/spaces` 서버-id)가 이 계약의 **선결 조건**이다. (평시 M2·M3·M6 admin 화면은 본래 GET→리스트→낱개 쓰기 구조라 동일 계약을 이미 충족 — 마법사가 같은 패턴을 재사용하면 된다.)
*   **마법사 ↔ 운영 화면 = 공유-분기 경계 (2026-06-22 확정 — 별개 UI, 특례 없음)**: 부트스트랩 화면(`/setup` 스텝)과 운영 화면(`/admin/spaces`·`/admin/members`)은 **별개 UI**다 — 같은 기능을 쓰더라도 과업 프레이밍이 다르다(마법사=선형·가이드·추가 위주 / 운영=임의접근·full CRUD·파괴적 포함). **공유되는 것은 UI가 아니라 그 아래 계층**: API·데이터 계약·검증·reconcile 계약·폼 프리미티브(`@omnihub/ui` R1 *로직 공유/인스턴스 앱 소유*, §11-11). 셸·노출 조작 집합·톤·크롬은 분기한다.
    *   **파괴적 조작 = 운영 인터셉터 재사용, 백엔드 특례 0**: 공간 삭제(critical)는 마법사에서도 **기존 전역 critical 승격 인터셉터(§11-6 항목 "전역 critical 승격 인터셉터")를 그대로 재사용**한다. **웹 critical 승격 = PASSWORD/MFA**(§2 2단계, frontend.md 위 단말별 표)이고 사용자는 **스텝1에서 비밀번호를 이미 생성**했으므로, 스텝4 오타 공간 삭제 → `403 critical-required` → 비밀번호 모달 → 자동 재개가 막힘없이 동작한다. ⚠️ **부트스트랩 critical 면제 같은 백엔드 특례를 두지 않는다**(critical 우회 경로 신설 = 보안 악취 + `configured` 신호는 스텝4 첫 공간 추가 시 true로 뒤집혀 "부트스트랩 중" 판정식으로 신뢰 불가).
    *   **세대원(스텝5)은 승격 불요**: 세대원 CRUD(생성·편집·제거)는 critical이 아니라 **`admin:*`**(critical 목록=게스트 PIN·DELETE 기기/공간·확장 remove에 미포함; 커미셔닝은 2026-06-22 resident 하향, `auth.md §2.5`). 부트스트랩 관리자=`__admin__`→`admin:*` 보유라 **기존 세션으로 전부 동작**(승격 모달 자체 불요). 잔여 관심사는 중복 email 방지(위 reconcile 계약)뿐.
    *   ⚠️ **월패드 부트스트랩 잔주(post-MVP)**: 공용 월패드는 critical 미지원(§2 2단계)이라 월패드에서 `/setup`을 돌리면 공간 삭제 승격이 불가하다. 정본 `/setup`은 웹이고 월패드 프론트는 최하위 우선순위이므로, 월패드 셋업은 **추가 전용 + 정정은 웹에서**로 둔다(post-MVP).
*   **스텝3 post-MVP 확장 — 평면도 템플릿/업로드 2경로(§13-7)**: 평면도 기능 ship 시 스텝3이 **① 템플릿 선택**(방 영역+기본 이름+이미지 일괄 구성, 이름·영역 수정) **② 자기 이미지 업로드+방 영역 직접 설정** **③ 이름만(현행 MVP)**로 확장. 템플릿=프론트 정적 자산, 백엔드 무변경(`PUT /api/floorplan`·`POST /api/spaces`·`PUT geometry` 재사용). MVP는 ③(이름만)으로 동결 유지.

## 12. 개인 모바일 앱 클라이언트 (3종 #3 — Capacitor, 2026-06-18 확정)

개인 스마트폰용 **Capacitor 래핑 앱**. 강인증 개인 단말이므로 critical 승격이 가능하고, 재실 presence·Matter 커미셔닝 네트워크 설정 등 **단말 하드웨어 의존 임무를 전담**하는 동시에, **일반 앱 표면(제어·Agent Chat·프로필/계정)도 갖춘다**(셸 레이아웃 §12-5, 공유 `@omnihub/ui` 소비). 별도 코드베이스(§1).

### 1) 인증·승격
*   aib-auth Browser SDK OAuth 로그인 + **네이티브 생체(Passkey FaceID/지문)**. **critical 승격 가능** — `/auth/token/elevate`(PASSKEY 서명) → 5분 `omnihub:critical`(§2 3)-3단계). PIN 승격 불가(v0.11.0).
*   민감정보는 **개인 단말이므로 Auto Revealed**(§9-B) — 마스킹 없음.
*   **admin:* caregiver(2026-06-21)**: 강인증 개인 단말이라 **admin:* 보유 시 웹과 동급으로 전 세대원 profileData 열람·편집 가능**(§9-B caregiver B, §11-10 M6/7). 비-admin 거주자는 본인만. (공용 월패드만 admin:* 구조적 제외 — §9-A 불변식.)

### 2) 재실 presence (D23-2 G2 — ✅ 옵션 1 확정 2026-06-21)
*   ✅ **재실 판정 = 옵션 1(앱 BSSID 자가보고 + TTL)**(G2 2026-06-21 확정, 정본 `svc-gateway.md` 재실 §·근거 `design/presence.md`). 앱이 **현재 접속 AP의 BSSID가 등록 홈 BSSID 집합에 속하는 동안 주기 하트비트**(`/api/presence/heartbeat`, `X-Presence-Token`) + 외출=하트비트 침묵 TTL(기본 30분) 추론, 지오펜스는 iOS wake 보조(~100m). 옵션 2(서버 스캐너)는 seam 덕에 무비용 후속 업그레이드로 보류 — 채택 시에만 앱 역할이 IP-브릿지 바인딩으로 전환(presence.md §7.3).
*   **앱이 하는 일(옵션 1 등뼈)**: ① **BSSID 읽기** — iOS `NEHotspotNetwork.fetchCurrent`(14+)·Android `WifiInfo.getBSSID()`(둘 다 Location 권한) ② **로컬 멤버십 매칭** — 현재 BSSID ∈ 홈 집합일 때만 하트비트(본문 `{present}`만, BSSID는 서버로 안 보냄) ③ **하트비트 펌프** — iOS region monitoring wake로 BSSID 확인 촉발 / Android foreground service·WorkManager ④ 등록 시 Gateway 발급 **장수명 기기 presence 토큰**으로 백그라운드 무재로그인 보고.
*   **앱이 안 하는 일**: 자기 WiFi MAC 보고(iOS/Android 모두 읽기 불가)·"고정 Wi-Fi 주소" 안내 — 둘 다 옵션 2(스캐너 MAC 추적) 관심사라 옵션 1엔 불요.
*   **홈 BSSID 집합 조립 = A(SSID-그룹 기회적 확장, 2026-06-21 확정)**: 앱은 한 번에 접속 AP 하나의 BSSID만 보므로 메시/다중 AP 세대에서 집합이 불완전 → false-away 위험. 조립 규칙: **등록 시 현재 BSSID + 그 SSID 저장 → 이후 presence ON·앱 포그라운드에서 같은 등록 SSID의 새 BSSID 관측 시 자동으로 집합에 추가**(SSID는 보안 식별자 아닌 **그룹핑 힌트**로만). 확장분은 authed 포그라운드 경로로 Gateway `presence_devices.home_bssids`에 upsert 동기(재설치 복구). **공유기 교체(SSID 변경)=재등록 프롬프트**. 자기유지·메시 커버·추가 UX 거의 0.
*   **권한·등록 흐름 상태머신 (2026-06-21 확정, 프로필 탭)**:
    ```
    [OFF] "재실 자동 감지" 토글 OFF (★기본 — 프라이버시)
      │ 사용자 ON →[EXPLAIN] 왜 필요한지 안내(재실 자동화·백그라운드 위치)
      →[PERMISSION] 위치 권한(foreground→background/Always; iOS 2단계·Android 백그라운드+foreground service) — BSSID 조회+iOS wake에 필수
         거부→[DEGRADED]
      →[REGISTER] POST /api/presence/device/register(인증, 홈 WiFi·현재 BSSID 동봉)→presence 토큰(X-Presence-Token) 발급·네이티브 저장
      →[ACTIVE] 네이티브 백그라운드 하트비트(§12-2·§12-6) — 프로필 탭에 재실/외출·last-seen 표시
         토글 OFF / 권한 회수 →[OFF]/[DEGRADED]
    ```
    *   **A. 기본 OFF·명시적 opt-in(확정)**: 백그라운드 위치=프라이버시 민감 → **기본 비활성**, 프로필 탭에서 켤 때만. presence는 보조 자동화라 꺼도 시스템 동작.
    *   **B. 권한 거부/회수 → DEGRADED(확정)**: "재실 자동 감지 비활성 — 위치 권한 필요" + 재요청 CTA. 강제 안 함.
    *   **C. 권한 셋 확정(옵션 1)**: 백그라운드 **Location 권한**(iOS wake 보조 + BSSID 조회 — 양 플랫폼 공통). iOS=Always(region monitoring wake) 2단계 요청 / Android=백그라운드 위치 + foreground service. (옵션 2 업그레이드 시 앱 권한은 오히려 축소 — 스캐너가 등뼈.)

### 3) Matter 커미셔닝 네트워크 설정
*   앱이 **신규 Matter 기기의 네트워크 설정(WiFi 자격 전달 등)을 단말에서 수행**한 뒤, Gateway를 통해 Matter 커미셔닝을 요청한다(2026-06-18 확정). 커미셔닝 결과는 WebSocket `commissioning_result`로 수신(§10-B).
*   네이티브 Matter SDK 연동은 Capacitor 플러그인 경로(`DESIGN.md` 프론트엔드 스택).
*   **커미셔닝 UI 상태머신 (2026-06-21 확정, 제어 탭 `[+ 기기 추가]`)**:
    ```
    [IDLE]→[ELEVATE] Passkey 생체→critical (취소/실패→IDLE)
      →[NATIVE_PROVISION] OS 커미셔닝 시트(BLE 탐색·QR 스캔·Wi-Fi/Thread 자격, 플랫폼 UI 주도)
         실패/취소→에러 / 성공→commissioning window 개방·pairing code
      →[BACKEND_COMMISSION] POST /api/devices/commission{pairing_code}→matter.js IP 세컨드어드민(202)
      →[WAITING] WS commissioning_result 대기(matter.js 60s 타임아웃 DM2)
         ├[SUCCESS] 토스트+기기목록 refetch → ★즉시 배정 프롬프트
         └[FAILURE] 에러+재시도 (TIMEOUT/DELIVERY_FAILED)
    ```
    *   **두 페이즈·두 실패원 분리**: 네이티브 프로비저닝(BLE/네트워크 — OS 시트 처리·표시) vs 백엔드 커미셔닝(matter.js IP — "OmniHub 등록 중…" 60s). 사용자 표시=`스캔→프로비저닝(OS)→등록 중→완료`.
    *   **A. 성공 직후 즉시 배정 프롬프트(확정)**: 커미셔닝된 기기는 미할당 → **바로 label+space 배정 폼**(M4 `PUT /api/devices/{node}/{ep}`, 모바일이 방금 추가했으니 자연). skip 시 미할당 잔존(나중 배정).
    *   **B. 재시도 = 백엔드부터(확정)**: 60s `TIMEOUT`/`DELIVERY_FAILED` → **pairing code 유효 시 `BACKEND_COMMISSION`부터 재시도**, 만료 시 `NATIVE_PROVISION`부터 재스캔. 네이티브 실패(BLE/네트워크)는 OS 시트 자체 재시도.

### 4) 알림 전달 — 네이티브 푸시 미도입 (2026-06-18 확정)
*   **FCM/APNs 네이티브 푸시는 도입하지 않는다.** 근거:
    *   **메신저(Telegram/Discord)가 무료·무운영·NAT-무관 릴레이**다(N6 fabric). 외출 중 critical/normal 알림은 메신저 봇으로 직접 전달되므로 별도 푸시 인프라가 불요하다.
    *   **원격 접근(remote control)을 거주자가 집안에서 열어두지 않으면 푸시를 받아도 조치할 수단이 없다** — 푸시 단독 가치가 낮다. 원격 터널링은 별도 운영 서버를 요구하므로 greenfield 단순성에 반한다.
    *   네이티브 푸시는 푸시 토큰 등록·갱신·만료 관리와 플랫폼별 페이로드 분기 등 **상시 운영 부담**을 추가하나, 메신저 릴레이로 동일 도달성을 무비용·무운영으로 확보한다.
*   **앱 내(in-app) 알림**은 WebSocket 토스트(N6 웹 소비자와 동형)로 처리한다 — 앱이 포그라운드/연결 상태일 때 한정. off-network·백그라운드 도달은 메신저가 정본 채널이다.
*   **재논의 트리거**: 메신저 미사용 사용자 비중이 높아지거나 원격 접근을 정식 도입하면 그때 푸시를 재검토한다(현재는 미도입으로 동결).

### 5) 셸 레이아웃 — 하단 탭 바 (제어 홈·대화·프로필, 2026-06-21 확정)
협소 세로 화면 + Capacitor 네이티브이므로 웹 2-pane·월패드 풀캔버스가 아닌 **네이티브 표준 하단 탭 바**를 쓴다. **3탭 — 기본(홈)=제어**:

*   **① 제어(홈, 기본 탭)**: 공간별 매터 기기 **리스트/그리드**(세로 스크롤), 역할별 렌더(§5), §8 ICD 위젯 공유. **평면도 미적용** — 폰 협소화면은 "너무 작게" 재발하므로 **그리드만**(평면도 1차 타깃=월패드 풀캔버스 §2, 웹=개요 보조 §13; 모바일 제외). `[+ 기기 추가]` = Matter 커미셔닝 개시(§12-3, 모바일 전담).
*   **② 대화 (Agent Chat — A 추가)**: **풀스크린** chat. **개인 OAuth 세션 신원 그대로 — PIN 위임 불요**(주머니 속 개인비서; 월패드 PIN 위임·웹 2-pane 스파인과 달리 모바일은 메신저앱식 풀스크린). 공유 chat 프리미티브(§11-11 `@omnihub/ui`/chat), WS 프로토콜(§3)·인라인 액션 카드(§8 위젯·§2-1 제안) 동일. OTT 발급도 본인 세션 JWT 직접(autoGrant·PIN 경유 없음).
*   **③ 프로필 (B 추가)**: 본인 프로필(**§9-B Auto Revealed — 편집 허용**, profileData via aib-auth) + **계정·보안(U12와 동일, §11-6-b)**: 비밀번호·MFA·Passkey·**PIN `setPin`** 전부 aib-auth Browser SDK 메서드(`changePassword`·`setupMFA*`·`passkeyRegister*`·`setPin`) 위임 — 추가 백엔드 0. **PIN 설정은 모바일/웹에서**(월패드엔 PIN 설정 화면 없음 → 모바일·웹이 PIN 등록 경로). admin:* 보유 시 세대원 관리(M6/7 caregiver)·온보딩도 이 영역. presence 상태·설정도 여기.

*   **chat 표면 3종 정리**: 웹=2-pane 한쪽 스파인(§11-6) · 월패드=헤더 호출 드로어(PIN, §2) · **모바일=풀스크린 탭(개인 세션)**. 셸·신원 배선은 앱 전용, chat 프리미티브·WS 클라이언트는 공유(§11-11).

### 6) 네이티브-웹 브리지 아키텍처 (Capacitor, 2026-06-21 확정)
모바일은 **WebView(웹 UI §12-5) + 네이티브 플러그인 + 공통 Gateway**의 3-레이어다. **원리: 웹 UI=오케스트레이션·표시 / 네이티브=하드웨어 능력 / Gateway(REST·WS)=공통 계약**. 결과는 WS 푸시로 UI에 역동기화돼 세 레이어가 한 상태를 공유한다.

```
WebView: 웹 UI(제어·대화·프로필 §12-5) ── 포그라운드 상호작용
   ↕ Capacitor 브리지 (Promise=요청응답 · Event=네이티브→JS 푸시)
네이티브 플러그인 ── Matter 커미셔닝 · presence · 생체/Passkey (모바일 전용 §11-11)
   ↕ (모든 레이어 동일) Gateway REST/WS
```

*   **흐름 1 — Matter 커미셔닝**(제어 탭 `[+ 기기 추가]`, 정본 `svc-matter.md §95`·DM2): ① (커미셔닝=`omnihub:resident`, **critical 승급 불요** — 2026-06-22 하향, auth.md §2.5) 웹 UI→**네이티브 Matter 플러그인**(iOS MatterSupport / Android Home Mobile SDK)이 **BLE 탐색·QR 스캔·Wi-Fi/Thread 프로비저닝**(matter.js는 IP 전용 `MATTER_DISABLE_BLE`이라 못 하는 BLE 네트워크 설정을 네이티브가 담당) ③ commissioning window 개방→임시 pairing code→JS 반환 ④ 웹 UI→`POST /api/devices/commission {pairing_code}`→matter.js가 **IP 세컨드어드민 커미셔닝**(`MatterService.Commission`) ⑤ 결과=WS `commissioning_result`(§10-B)→토스트·기기목록 refetch. **역할 분리**: 네이티브=BLE/프로비저닝 · 백엔드 matter.js=IP 패브릭 컨트롤러 · 웹 UI=버튼+표시. 기존 REST 경로 그대로 재사용(월패드·웹도 동일 WS 결과 소비).
*   **흐름 2 — presence**(백그라운드 자율, 프로필 탭이 설정, §12-2·DESIGN D21-7): **WebView가 잠들어도 동작해야** 하므로 네이티브 백그라운드가 자율 수행. ① 프로필 탭: 위치 권한+기기 등록(홈 WiFi·현재 BSSID 동봉)→`POST /api/presence/device/register`(인증)→Gateway가 장수명 **presence 토큰**(`X-Presence-Token`) 발급 ② **네이티브 플러그인이 백그라운드에서** 현재 BSSID 감지→홈 BSSID 집합 로컬 매칭+지오펜스 wake→매칭 시 주기 `POST /api/presence/heartbeat`(Tyk keyless+`X-Presence-Token`, **WebView·세션 무관·재로그인 없음**) ③ Gateway 단일 writer→`state:home:presence`+`presence_updated` ④ 웹 UI(프로필 탭)는 **상태 표시·권한 관리만**. 신원=토큰 바인딩(위치/BSSID 신원 미포함). (G2 ✅ 옵션 1 확정 — BSSID 집합 조립 A, §12-2.)
*   **경계 요약**: 포그라운드 하드웨어(커미셔닝)=웹이 Promise로 플러그인 호출→결과 JS+WS / 백그라운드 자율(presence)=네이티브가 자기 토큰으로 독립→웹은 설정·표시 / 모든 레이어가 동일 Gateway REST·WS에 붙어 **WS 푸시로 UI·네이티브가 한 상태 공유**. 제어·chat·프로필 UI=공유 `@omnihub/ui`, 커미셔닝·presence·생체=모바일 전용 플러그인(§11-11).

## 13. 평면도 공간배치 인프라 (공간 기하 — 설계 ✅ 완결 / 구현 post-MVP 이연, 3종 공유, 2026-06-21)

> **상태(§11-9 원장):** 설계 **✅ 완결**(본 §13 전체 + §13-6 forward-spec). 구현은 **post-MVP 이연**. "post-MVP"는 구현 시점만 가리키며, 화면·계약·데이터 모델은 여기서 확정됐으므로 시각화·구현이 가능하다.

기기를 아파트 평면도에 공간 배치로 표출한다. **소비 분기**: 월패드=풀 캔버스 평면도(1차 타깃·핀 직접제어·상태 표시, §2-1) · 웹=좁은 패널 개요/내비 보조(§11-6) · 모바일=제외(그리드만, 폰 협소 §12-5). **좌표 미설정·평면도 미작성 세대 = 그리드 폴백**(graceful degrade — 평면도는 순수 enhancement). **MVP 출시는 카드 그리드**, 평면도는 구현 트랙에서 가산.

**구성 3요소**: ① 평면도 이미지(세대당 1장, 단층 전제) · ② 기기 좌표(x/y, 정규화 0~1) · ③ 방 영역(선택 — 결정 1).

### 1) 이미지 계약 (✅ 확정)
*   **SVG 우선 + 투명 배경**: 평면도=선화라 벡터가 최적(무한 스케일·수십 KB). **투명 SVG**로 앱 테마 표면 위에 떠 레이어드 합성(아래). **선 색 = `currentColor`(테마 중립) 정규화** → 앱이 테마별 재색칠(다크엔 밝은 선·글래스엔 반투명). 픽셀 제한 없음(viewBox), **파일 ≤ 2 MB**, ⚠️ **서버 sanitize 필수**(`<script>`·이벤트핸들러·`foreignObject`·외부 ref 제거 — SVG XSS 차단).
*   **래스터 폴백(PNG/JPG)**: 긴 변 ≤ 4096px(4K 벽 패널 여유)·≥ 512px, **파일 ≤ 5 MB**, 초과 시 서버 다운스케일·EXIF 제거. **투명 필요 시 PNG만**(JPG 알파 없음).
*   **종횡비 자유**: 표시 `object-fit: contain`(레터박스). **좌표 정규화(0~1)**라 종횡비·표시 스케일 무관(월패드 풀·웹 축소 동일 좌표).

### 2) 레이어드 렌더링 모델 (✅ 확정)
```
레이어 3: 기기 핀 (상태별 빛남·탭 제어) ──── 앱 렌더(x/y 정규화)
레이어 2: 방 영역 틴트 (결정 1-B 채택 시) ── 앱 렌더
레이어 1: 평면도 SVG (투명·방 선 geometry) ── 업로드분(currentColor 재색칠)
레이어 0: 앱 테마 표면 (월패드 글래스 §2 / 다크) ─ 앱 제공
```
투명 SVG라 **배경·상태 틴트는 앱이 통제**(앱 레이어가 비침), SVG는 **선 geometry만** 제공 → 관심사 분리·테마 융화.

### 3) 기하 범위 = B (핀 + 방영역, ✅ 결정 1 확정 2026-06-21)
**이미지+기기 핀+방 영역**(사각 zone, space_id 매핑). 방 영역이 ① 웹 드릴다운 줌 타깃 ② 월패드 방별 상태 틴트를 모두 제공. (A 핀만은 웹에서 "작은 핀 직접 탭"=너무작게 재발이라 폐기.)

### 4) 소비 모델 — 단일 평면도 + 줌 드릴다운 (✅ 확정)
**세대당 평면도 1장**으로 3종 커버(별도 per-room 이미지 불요):
*   **월패드(풀 캔버스)**: 전체 평면도 상시 표출(드릴다운 불요), **방별 상태 틴트**(어느 방 켜졌나 glanceable) + 핀 직접 제어.
*   **웹(좁은 패널)**: 미니맵(전체, 작음) → **방 영역 탭(큰 타깃) → 그 방 bbox로 줌/팬**(단일 SVG를 transform, 벡터라 무한 선명) → 확대된 방에서 핀 탭. 방별 별도 이미지 없이 단일 평면도 줌으로 드릴다운.
*   **모바일**: 제외(그리드만). · 공통: 좌표 미설정·평면도 미작성 → **그리드 폴백**.

### 5) 핀 표현 + device_type 아이콘 (✅ 확정)
핀 = **아이콘(정체) + 글로우(상태) + 라벨**:
*   **정체 = 아이콘**(device_type 기반 §5): `조명→전구`·`도어락→자물쇠`·`블라인드→블라인드` 등. **canon 확장 — `device-types.json`을 `{en, ko, icon}`으로**(`packages/device-canon`, 3종 공유 정적 자산) + **Matter device_type별 SVG 아이콘 세트를 `@omnihub/ui`에 미리 준비**(`currentColor` 재색칠·벡터, 평면도/그리드 공용). 폴백 2-tier: device_type 아이콘 → **역할(role) 아이콘** → 제네릭(§5 graceful degrade 일관, cluster-set 추측 안 함).
    *   **포맷 정책 — 아이콘=SVG 강제 / 평면도 이미지=SVG 우선+래스터 폴백(구분)**: device_type 아이콘은 **우리가 큐레이션하는 유한 세트**(우리 제작 자산)라 **SVG 강제**(테마 `currentColor` 재색칠 + 다중 크기/DPI 무한 선명이 요건, 래스터 쓸 이유 없음). 반면 평면도 이미지(§13-1)는 **세대주 업로드**라 유연성 위해 SVG 우선 + 래스터 폴백 허용. 성격(우리 자산 vs 사용자 업로드)이 달라 정책도 다르다.
*   **상태 = 색·글로우**(레이어 3, on/off·밝기·열림). **라벨 = 사용자 `label`**: 월패드=핀 아래 상시 / 웹=줌·탭 시 노출(미니맵 가림 방지).
*   **탭 → §8 ICD 제어 위젯**. 핀=**node(물리 위치) 단위** — 다엔드포인트 노드는 한 핀→탭 시 endpoint별 제어 펼침. 근접 핀=약한 클러스터링/오프셋(줌 시 펼쳐짐).

### 6) 데이터 스키마·오서링·아이콘 (forward-spec ✅ 확정 2026-06-21 · 구현 미반영)

> **forward-spec 경계**: 아래는 **post-MVP gateway.db v2 마이그레이션** 설계다. db-schema.md v1 baseline은 동결(R14·G7)이라 **여기가 정본**이며, 백엔드 트랙이 구현 시 v2 마이그레이션으로 반영한다. db-schema.md엔 발견용 포인터만 둔다.

*   ✅ **스키마 (2026-06-21 확정 — gateway.db v2 가산, 기존 `spaces`·`device_registrations` 불변)**: 이미지 저장 = **SQLite BLOB**(단일세대·1장·≤5MB라 크기 무문제, 백업이 기존 `gateway.db .backup` 하나로 통일·교체 원자성·파일↔DB 불일치 없음). 셋 다 **선택적**(미설정=그리드 폴백, 평면도는 순수 enhancement).
    ```sql
    -- 평면도 이미지 (세대당 1장 — 단일세대 단일 행)
    CREATE TABLE floorplan (
      id         INTEGER PRIMARY KEY CHECK (id = 1),  -- 단일 행 강제
      image      BLOB    NOT NULL,                    -- SVG(sanitize 후) 또는 래스터 바이트
      format     TEXT    NOT NULL CHECK (format IN ('svg','png','jpg')),
      version    INTEGER NOT NULL DEFAULT 1,          -- 교체 시 +1 (ETag·클라 캐시 무효화)
      updated_at TEXT    NOT NULL                     -- ISO 8601
    );  -- 업로드=INSERT OR REPLACE(version=기존+1), 삭제=DELETE → 그리드 폴백
    -- 기기 핀 좌표 (핀=node 단위, ep 아님 → 별도 테이블; device_registrations PK는 (node_id,ep)라 컬럼가산 시 다엔드포인트 중복)
    CREATE TABLE device_placement (
      node_id TEXT PRIMARY KEY,                       -- device_registrations.node_id 참조(노드 전체 제거 시 앱이 orphan 정리)
      x       REAL NOT NULL CHECK (x BETWEEN 0 AND 1),
      y       REAL NOT NULL CHECK (y BETWEEN 0 AND 1)
    );
    -- 방 영역 (사각 bbox, 정규화 0~1)
    CREATE TABLE space_geometry (
      space_id TEXT PRIMARY KEY,                      -- spaces.id 참조(공간 DELETE 시 앱이 동반 삭제 — 기존 무-FK 관행)
      x REAL NOT NULL CHECK (x BETWEEN 0 AND 1),
      y REAL NOT NULL CHECK (y BETWEEN 0 AND 1),
      w REAL NOT NULL CHECK (w BETWEEN 0 AND 1),
      h REAL NOT NULL CHECK (h BETWEEN 0 AND 1)
    );
    ```
    *   **canon `device-types.json` `{en,ko}` → `{en,ko,icon}` 확장**(DB 아닌 `packages/device-canon` 정적 자산 — §13-6-③). `icon`=안정 키("bulb"·"lock" 등), 실 SVG는 `@omnihub/ui`. 폴백 2-tier: device_type icon → role icon → 제네릭(§13-5·§5 graceful degrade 일관).
*   ✅ **오서링·라우트 (2026-06-21 확정, `/admin/spaces`(M3) 확장)**: 인가 = **전부 `omnihub:resident`**(평면도=순수 enhancement·그리드 폴백 상존·재업로드 용이라 삭제도 저위험 → critical 마찰 불요; `space_geometry`는 공간 DELETE(critical)에 동반 자동 정리라 별도 critical 불요).
    | 메서드·라우트 | 인가 | 설명 |
    |---|---|---|
    | `PUT /api/floorplan` | resident | 이미지 업로드/교체(raw 바이트+format). 서버 **SVG sanitize / 래스터 다운스케일·EXIF 제거**(§13-1) 후 `floorplan` BLOB `INSERT OR REPLACE`, `version`+1 |
    | `DELETE /api/floorplan` | resident | 이미지 삭제 → 그리드 폴백 |
    | `GET /api/floorplan/image` | resident | 이미지 **바이트**(Content-Type+**ETag=version**, 캐시 가능 — `version` 변경 시에만 refetch) |
    | `PUT /api/devices/{node}/placement` | resident | 핀 좌표 `{x,y}`(node 단위 drop-commit, device 라우트 계열 재사용). 본문 없음/DELETE=핀 제거 |
    | `PUT /api/spaces/{space_id}/geometry` | resident | 방 bbox `{x,y,w,h}`. DELETE=영역 제거 |
    *   **소비 계약 = live-bound 단일 경로(§11 원칙)**: 핀 좌표(node)·방 영역(space)·이미지 `version`을 기존 **홈 프로필 동기 경로**(`GetHomeProfile` 스냅샷 + 홈 프로필 Redis 투영(`state:home:spaces`·`state:device:reg`) + `profile_updated` 이벤트)에 접어 넣는다(현 spaces·device reg 동기와 동일 경로 → 재오서링이 월패드·웹에 라이브 전파, 추가 채널 0). 이미지 **바이트만** `version` 기반 별도 GET(ETag 캐시). 월패드 풀·웹 드릴다운 공용. (정확한 Redis 키 배치는 v2 구현 시 확정 — placement=device reg 투영, geometry=spaces 투영이 자연.)
    *   **오서링 UX**(`/admin/spaces` M3): 이미지 업로드(드래그/파일) → 방 zone 드래그(사각) → 기기 핀 드래그(미할당 풀에서 배치). drop마다 per-item PUT 커밋(낙관적 갱신). 미배치 기기·미작성 평면도=그리드 폴백 안내.
*   ✅ **아이콘/canon 설계 (2026-06-21 확정 — 자산 제작은 이연)**: §13-5 정책(SVG 강제·`currentColor`·2-tier 폴백) 위에 다음을 확정.
    *   **canon 스키마 확장**: `device-types.json` 각 엔트리 `{en,ko}` → **`{en,ko,icon?}`**(`icon` optional). **`icon`=공유 아이콘 키**(device_type별 1:1 아님) — 변종은 같은 키 재사용으로 ~91 device_type을 작은 큐레이션 세트(~25키)가 커버. 예: `256/257/268/269 ColorTemperature… → "bulb"`, `266/267 → "plug"`, `259/260/261/271/272 → "switch"`, `10/11 → "lock"`, `514/515/560/561/574 → "blind"`, `769/778 → "thermostat"`, `322/324/325 → "camera"`, `321/323/326/328 → "doorbell"`. **`icon` 미지정(인프라 device_type: RootNode·OtaProvider·Aggregator 등)=role 폴백** → 제네릭(§5 graceful degrade 일관).
    *   **자산 규약(`@omnihub/ui`)**: 아이콘 키 1개 = SVG 1개(`currentColor` 단색·정사각 viewBox·평면도 핀/그리드 카드 공용). 3종 클라이언트 공유(§11-11). 키 네임스페이스=가전 도메인 안정 명칭(`bulb`·`plug`·`switch`·`lock`·`blind`·`thermostat`·`fan`·`ac`·`air`·`sensor-motion`·`sensor-contact`·`sensor-climate`·`sensor-leak`·`sensor-smoke`·`camera`·`doorbell`·`speaker`·`tv`·`washer`·`dryer`·`dishwasher`·`fridge`·`oven`·`cooktop`·`vacuum`·`evse`·`meter`·`valve` 등).
    *   **자산 제작 완료(2026-06-21)**: ① `device-types.json` `icon` 키 배선 완료(76 device_type 매핑·`_meta.icon_policy` 주석, 인프라/모호 15종=role 폴백) ② 키별 SVG 41종 제작(`packages/device-canon/icons/{key}.svg`, currentColor 24×24) ③ role 폴백 아이콘(`target`/`controller`/`sensor`/`generic`) 포함. 컨택트시트 렌더 검증.

### 7) 평면도 템플릿 라이브러리 — bootstrap 공간 등록 2경로 (설계 ✅ 완결 2026-06-21 / 구현 post-MVP)

> **백엔드 영향 0.** 템플릿은 **순수 프론트 정적 자산 + 기존 §13-6 라우트 재사용**이라 신규 백엔드 계약이 없다(Gateway는 템플릿을 모름 — template-agnostic). zone·이미지 의존이라 **구현 post-MVP**(§13 평면도와 동반). MVP 템플릿은 방 이름만(D19 "기본 아파트 템플릿 제안")이고, 본 절은 그 **+zone +이미지 상위집합**.

*   **목적**: bootstrap **공간 등록**(setup §11-12 스텝3)을 **2경로**로 — ① 템플릿 선택 ② 자기 이미지 업로드. 템플릿 = `{평면도 SVG, 방 영역 + 기본 이름}` 번들이라, 선택 시 공간·영역·이미지가 한 번에 구성되고 세대주는 이름·영역만 다듬는다.
*   **라이브러리 = 프론트 정적 자산, `web` 컨테이너 온디맨드 서빙(2026-06-22 정련 — §5 배포 전략)**: 아이콘(빌드 번들)과 달리 템플릿은 **오서링 1회·무거움**이라 각 빌드에 동봉하지 않고 **web 정적 컨테이너 공유 경로에서 fetch**한다. 예 `/assets/floorplan-templates/{id}/{plan.svg, zones.json}` — 웹(`/setup`)·월패드 셋업이 **한 copy를 공유 fetch**(새 ingress의 web 컨테이너가 두 빌드+`/assets` 호스팅; **모바일은 평면도 미오서링이라 미참조**). 소스는 모노레포(예 `packages/floorplan-templates/`)에 두고 **배포 시 web 정적 디렉터리로 복사**. **자체 제작**(분양 평면도는 저작물 → 라인아트 자체 드로잉). 라이브러리 관리 = 파일 편집(아키타입 ~5–15종: 84㎡ 3bay 판상형 등). gateway는 여전히 template-agnostic(백엔드 무변경).
    *   **`zones.json` 규격**: `{ "label": "84㎡ 3bay 판상형", "zones": [ {"x":0,"y":0,"w":0.4,"h":0.5,"default_name":"거실"}, … ] }` — 좌표 정규화 0~1, `default_name`=세대주 수정 가능한 방 기본 이름.
*   **선택 흐름 = 기존 §13-6 라우트 재사용(신규 백엔드 0)**: 프론트가 선택 템플릿을 읽어 ① SVG → **`PUT /api/floorplan`**(→ gateway.db BLOB, 서버 sanitize=우리 자산이라 no-op·안전 기본값) ② zone별 `default_name` → **`POST /api/spaces`**(세대주 수정 가능) ③ zone bbox → **`PUT /api/spaces/{id}/geometry`**.
*   **이미지 = BLOB 복사(업로드와 동일 취급)**: 선택 템플릿 이미지를 gateway.db BLOB로 복사 → 런타임 이미지 출처는 **항상 BLOB 하나**(`source`/`template_id` 판별자 불요, §13-6 `floorplan` 스키마 **무변경**).
*   **업로드 경로(②)**: 동일하되 사용자 제공 이미지 + 방 영역 **직접 드래그**(§13-6 오서링). 템플릿/업로드 모두 결과 데이터(spaces·space_geometry·floorplan)는 동형 → 소비(렌더)는 출처 무관.
*   **핀 좌표는 항상 사후 오서링**: bootstrap 시점엔 기기가 커미셔닝 전이라 핀 불가. 템플릿/업로드는 *이미지+방영역+방이름*까지만, 기기 핀(`device_placement`)은 기기 추가 후 `/admin/spaces`(§13-6).
