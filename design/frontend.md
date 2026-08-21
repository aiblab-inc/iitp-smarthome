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
| **관리자/사용자 웹** | 데스크톱/브라우저 | aib-auth Browser SDK OAuth(ID/PW — ID=username, v0.17.0) | 일반 사용자 대시보드 + Agent Chat(개인 세션 신원, PIN 위임 불요 §11-6) + 관리(`admin:*` scope) |
| **모바일 앱** | 개인 스마트폰(Capacitor) | Browser SDK **비밀번호 로그인**(2026-06-30 단순화 — Passkey/생체·MFA 미지원) + presence(✅ G2 옵션 1 — 홈 WiFi BSSID+TTL 자가보고, 지오펜스 iOS wake 보조) | 개인 제어 · **Agent Chat(개인 세션 신원 — 주머니 속 개인비서, PIN 위임 불요)** · 재실 presence · Matter 커미셔닝 네트워크 설정 (프로필·계정·민감정보 surface 없음 → 웹 전용 §12-1) |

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

> **웹 구현 정합 정정(2026-06-30, 월패드 착수 전 — 웹 Stage 1·2 결과 반영):** 웹이 먼저 구현되며 "공유"의 실제 경계가 드러났다. 월패드 착수 전 정정 4건:
> - **B(공유 위젯 추출 — 결정: 추출):** 설계 캐논("기기 카드·제어 위젯·chat 프리미티브 = `@omnihub/ui` 공유, 클라이언트별 중복 구현 금지" §1·§8 line 240·§11-4)은 **아직 미실현** — 웹은 헤드리스 `deviceStore`(R1 로직)·`FloorplanView`·`DeviceIcon`·`deviceCanon`만 공유로 추출했고 `DeviceCard`·`ChatPane`은 web-app-local(코드 주석 "승급 후속"). **결정 = 월패드 착수 전 `DeviceCard`+chat 프리미티브를 `@omnihub/ui`로 승격**(dumb/controlled, §11-6 항목3 R1)해 캐논 복원. 월패드가 두 번째 소비자라 지금이 추출 적기.
> - **C(WS 클라이언트 — web 전용, 월패드 2-WS 별도):** 웹 `WSProvider`(`frontend/web/src/WSContext.tsx`)는 **app-local·단일 개인세션·OTT 출처=browser SDK `issueOneTimeToken`**이라 월패드 재사용 불가. 월패드는 ① device-baseline WS=in-band **client 토큰**(SDK 아님) ② chat user WS=OTT 출처 `/api/wallpad/chat-auth`(SDK 아님) ③ **2소켓 동시**(§4·`auth.md §2.1`). **결정 = 메시지 라우팅 코어(`onChat`/`onFloorplan` 레지스트리·`device_state→store`)를 `@omnihub/ui`로 auth-주입형 추출**, auth 부트스트랩은 클라별. 구 "WS 클라이언트 공유"(§1) 주장은 이 형태로 정정.
> - **D(canon ko 네이밍):** 웹 `DeviceCard`는 `label || node_id`로 **canon ko 폴백 누락**(§5·§2-1 line 61 = `label → canon ko → en`). B 추출 시 canon 네이밍 추가 필수.
> - **E(평면도 — 정합):** 웹이 `FloorplanView`·`/api/placements` 분리·scope-aware refetch·`pinRadius`(월패드 기본 0.34)까지 구현해 §13-6·§11-6과 정합. **월패드 평면도 ✅ 배선 완료(2026-06-30)** — `ControlCanvas` 평면도 1차 뷰(있으면 기본)+그리드 폴백·핀 직접제어(on/off)·방 클릭→그리드, `onFloorplan{scope}` live-sync·`/api/floorplan`+`/api/placements`(geometry 분리) 반영. 잔여=post-MVP 자산뿐(§13 추적).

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
*   **chat — 호출형 우측 드로어(PIN 인증·일시)**: 헤더 **[💬 대화]** 탭 → **이름 선택**(목록 = Gateway `GET /api/wallpad/members`, `{id, name}`만 투영 — `svc-gateway.md` 인증 관련) **+ 4~6자리 PIN 위임**(월패드가 Gateway `POST /api/wallpad/chat-auth` 호출 → Gateway가 `gateway-s2s` 자격으로 `IssuePinToken`·OTT 대행, `auth.md §2.9` (B) Gateway 중개) → **우측 드로어 슬라이드**로 임시 오픈, 실제 사용자 신원에 바인딩(개인화·도구 인가·attribution). PIN 토큰은 거주자 baseline로 down-scope(admin:*·critical 제외, §9-A 불변식). **무활동 타임아웃/세션 종료 시 드로어 자동 닫힘·재인증** → 제어 풀 캔버스 복귀.
    *   **PIN 입력 = 온스크린 숫자 키패드(✅ 확정·구현 2026-08-21)**. 월패드는 **키보드 없는 공용 거치 단말**이라 네이티브 `<input>` 로는 PIN 을 받을 수 없다. 요점은 키패드를 *얹는* 게 아니라 input 을 **대체**하는 것 — input 이 남아 있으면 탭할 때 OS 가상 키보드가 뜨고, 구 구현의 `autoFocus` 는 드로어가 열리자마자 띄웠다. 현 구현엔 `.wp-auth` 안에 입력 요소가 **0개**이고 자릿수만 dot 으로 표시한다(값 비노출). 배치 = 전화식 3×4(`123`/`456`/`789`/`⌫·0·전체 지움`, 도어락·ATM 관례), 키 높이 64px. **자동 제출 없음** — PIN 이 4~6 **가변**이라 어느 자릿수도 안전한 제출 지점이 아니다(4 에서 보내면 5·6자리 사용자의 앞 4자리가 오제출, 6 에서만 보내면 짧은 PIN 은 혜택 없음) → 확인 버튼 유지, ≥4 에서 활성. 인증 실패 시 PIN 자동 비움(키패드엔 전체 선택·삭제가 없어 남겨두면 지우는 것 자체가 일이다). **셔플 키패드(자릿수 무작위 배치)는 미채택** — 뱅킹 앱 관행이지만 세대 내 단말이고, 프로필 모델이 고령·인지수준을 1급 필드로 다루는 시스템에서 근육기억 파괴는 실비용이다. 위젯 = `@omnihub/ui` `PinPad`(dumb/controlled, 입력 규칙은 순수 함수 `applyPinKey` 로 분리해 DOM 없이 검증) · 배선 = 월패드 `ChatDrawer`(R1).
    *   **⚠️ 잔여 키보드 의존 = `ChatComposer`(자유 텍스트)**. PIN 을 키패드로 바꿔도 **인증 직후 만나는 다음 화면이 텍스트 입력**이라 월패드의 키보드 의존은 남는다. 해법은 풀 온스크린 키보드 또는 음성 입력이고 별도 트랙이다. **음성 선행 제약 — 경로마다 다르다(2026-08-21 조사, 초판 정정)**: Tyk 는 평문 HTTP `:8080` 서빙이고(`deploy/tyk/tyk.conf` 에 TLS 설정 없음) 월패드가 LAN IP 로 접속하면 secure context 가 아니다. 여기서 두 경로가 갈린다 — ⓐ **`getUserMedia` 는 secure context 필수**(MDN "Features restricted to secure contexts" 명시) → 오디오를 직접 녹음해 올리는 **서버 STT 경로는 하드 블록**. ⓑ **`SpeechRecognition`(Web Speech API)은 그 제한 목록에 없다** → 평문 HTTP 에서도 동작한다. 단 Chrome 은 HTTPS 면 권한을 1회만 묻고 아니면 **매 인스턴스 재요청**하므로, 키오스크에선 발화마다 권한 다이얼로그가 떠 사실상 못 쓴다(차단이 아니라 UX 붕괴). ⚠️ 초판은 ⓑ까지 "브라우저 단 차단"으로 적었는데 **과한 서술이라 정정한다.** 결론적으로 TLS 도입 / 키오스크 오리진 예외 / localhost 구동 중 하나는 어느 경로든 사실상 선행이지만, **차단의 성질이 다르다**(ⓐ=불가, ⓑ=권한 재요청). **Web Speech 는 더 이상 클라우드 전용이 아니다** — Chrome 139(2025-08)+ 는 온디바이스 모드를 지원한다(`SpeechRecognition.available()`·`install()`·`processLocally:true`). `processLocally` 를 강제하면 오디오가 단말을 벗어나지 않아 로컬 LLM 정책과 정합한다. **한국어 팩 가용 여부는 정적 단정 대상이 아니라 런타임 프로브 대상**(`available({langs:['ko-KR'],processLocally:true})` → available/downloadable/unavailable). **⚠️ PIN 은 음성 대상이 아니다** — 공용 단말에서 소리 내어 말하면 비밀이 아니다. 스트리밍 + 자동화 제안 시 **[수락/거절] 카드**. 개인 단말(웹·모바일)은 개인 세션이라 PIN 위임 불요(§11-6 대조).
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
    *   *개인 모바일 앱(Capacitor)*: **비밀번호 재입력**(PASSWORD elevate)으로 critical 승격을 수행합니다(2026-06-30 단순화 — 생체/Passkey 미사용, §12-1).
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
  { "type": "device_state", "node_id": "node-0001", "ep": 1, "cl": 6, "attribute": "onOff", "value": 0 }
  ※ cl(cluster) 필수 — 스토어 키가 node:ep:cl:attribute(§8·§11-6, 2026-06-30 웹 구현 반영). 같은 attribute명(measuredValue 등)을
    여러 클러스터가 써 cl 없이는 키 충돌. Gateway DeviceStateMsg 정본(services/gateway/main.go).

수신 (확장 라이프사이클 상태 변경 푸시 — 대시보드, §11-5):
  { "type": "extensions_changed", "name": "kma", "extension": { /* sys:extensions[name] 스냅샷: catalog/desired/actual/status/config_version */ } }
  { "type": "extensions_changed", "name": "kma", "removed": true }   // Remove(deprovision) 시

수신 (확장 상태 데이터 갱신 신호 — 확장 전용 UI, §11-5 D32):
  { "type": "ext_state_changed", "name": "kma" }   // signal-only(payload 없음) — Gateway가 event:ext:{name}:* PSUBSCRIBE 중계.
                                                   // /ext/{name}·홈 위젯이 GET /api/extensions/{name}/ui 를 refetch (rules_updated 동형)
```

> Gateway→대시보드 WS 푸시 전체: `chat`·`automation_suggestion`·`device_state`·`unassigned_changed`(§10-A)·`commissioning_result`(§10-B)·`extensions_changed`(§11-5)·`ext_state_changed`(§11-5 D32).

---

## 4. 인증 & 인가 흐름

*   **일반 브라우저/모바일 환경**: `aib-auth` Browser SDK를 통해 대화형 OAuth 2.0 로그인(ID/PW — 로그인 ID=**username**, v0.17.0 email 로그인 폐지)을 수행하여 사용자 JWT 토큰을 취득합니다.
*   **공용 월패드(Wallpad) 환경 (자동 로그인)**:
    *   Vite 빌드(`/wallpad/`)인 경우, 사용자 직접 로그인을 우회하고 **자신을 식별하는 client 토큰 1개**(`sub=wallpad-s2s`, scope·audience 분리 없음)를 얻는다. ⚠️ **부트스트랩 = Gateway 네트워크-게이트 브로커(2026-06-30 확정, `auth.md §2.1`)**: 공용 브라우저 빌드라 `client_secret`을 번들에 담지 않고, **`GET /api/wallpad/bootstrap-token`**(키리스·신뢰 네트워크 게이트)에서 client 토큰을 받는다 — secret은 Gateway 서버측 env(`WALLPAD_S2S_CLIENT_SECRET`, 시드와 동일 값)에만 두고 Gateway가 `POST {AUTH_SERVER_URL}/auth/token`(client_credentials, 내부 직접)을 대행한다. (구 "브라우저가 직접 `/idp/auth/token` 호출" 서술은 폐기.) 반환 토큰은 진짜 `wallpad-s2s` client JWT라 이후 검증 경로 무변경. 이 토큰으로 **Tyk/Gateway 공개 경로만** 사용하고 aib-auth `/internal`엔 닿지 않는다(`auth.md §2.1`).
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
> - **평면도 템플릿 = 온디맨드 서빙**(§13-7) — `web` 정적 컨테이너 공유 경로(`/assets/floorplan-templates/…`)에서 오서링 시 fetch. 근거: ① **오서링 전용**(bootstrap/setup 1회)이라 메인 번들 인플레 불요, ② 별도 자산(평면도 geometry `plan.json`), ③ 주 소비=웹·월패드(setup), **모바일은 평면도 미오서링이라 미번들**. web·월패드 빌드가 **한 copy를 공유 fetch**(각 빌드 중복 동봉 회피 — 새 ingress의 web 컨테이너가 두 빌드+`/assets` 동시 호스팅).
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
*   **Passkey 등록 UI 흐름 (✅ 해소 2026-06-21)**: aib-auth Browser SDK `passkeyRegisterInitiate/Verify`·`deletePasskey`·`getMFAStatus().passkeys`로 backed. 귀속=웹 `/profile` 계정·보안 섹션(§11-6-b U12). (setup 마법사는 인라인 등록 스텝을 두지 않는다 — PIN과 동일하게 본인만 설정 가능하므로 전원 `/profile` self-register, setup 은 완료 화면 안내만. 2026-06-30 확정.) 별도 규격 신설 불요.
*   **모바일 앱 = Capacitor 네이티브 (확정)**: 단일 SPA의 반응형 리플로우/PWA 오프라인 방식은 폐기하고, 개인 모바일은 별도 Capacitor 앱(§12)으로 구현한다(네이티브 Matter SDK·presence 백그라운드 wake 의존; 생체는 미사용 — critical=비밀번호 §12-1).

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
        *   `{ "type": "device_state", "node_id": "node-0001", "ep": 1, "cl": 6, "attribute": "onOff", "value": 1 }` (cl 필수 — §3 주석)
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
    *   *식별*: 월패드 앱 빌드(`VITE_DEVICE_TYPE === 'WALLPAD'`). ⚠️ **2026-06-21: 월패드는 세대원 프로필/민감정보 surface를 더 이상 렌더하지 않는다**(관리 모달·민감정보 열람 폐기 §2-3) → **아래 A 마스킹 정책은 적용 대상 소멸(N/A·vestigial)**. 프로필·민감정보는 개인 사용자 웹(`/profile`) 전용(모바일도 2026-06-30 제거 — 아래 2).
2.  **개인 모바일 앱 (Personal Mobile — 3종 #3)**
    *   *식별*: Capacitor 런타임(`@capacitor/device`) 또는 모바일 빌드. ⚠️ **2026-06-30: 모바일은 프로필·민감정보 surface를 더 이상 렌더하지 않는다**(§12-1 단순화 — 프로필·계정 웹 전용·비밀번호 로그인) → **아래 B 마스킹 정책은 모바일에 적용 대상 없음**(공용 월패드 §9-A와 동형 N/A·vestigial). B 정책은 이제 **개인 사용자 웹**에만 유효(아래 3).
3.  **관리자/사용자 웹 (3종 #2)**
    *   *식별*: 웹 빌드. 강인증(OAuth+MFA/패스키) **개인 로그인 세션**이므로 본인 데이터 **Auto Revealed**(B 정책 — 2026-06-30 이후 B의 유일한 적용 클라이언트). 단, 공용 PC 우려가 있는 환경은 운영 정책으로 무활동 타임아웃 재마스킹을 적용할 수 있다.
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

#### B. 개인 단말 환경 렌더링 정책 (Auto Revealed)
> ⚠️ **2026-06-30 — 적용 클라이언트 = 개인 사용자 웹뿐.** 모바일은 프로필·민감정보 surface 제거(§12-1·device-context 2)로 본 B 정책 **N/A**. 아래 "모바일" 표기는 역사적 보존이며 **웹으로 읽는다**(웹=OAuth+MFA 개인 로그인 세션).
*   **즉시 노출 허용**:
    *   강인증 개인 로그인 세션(웹 OAuth+MFA/패스키)이 입증된 개인 단말 환경에서는, 별도 오버레이 잠금 없이 **모든 민감 정보의 상시 노출 및 편집 입력을 즉시 허용**합니다.
    *   (구 "모바일 포그라운드 복귀 시 1회성 생체 재검증" 설계는 **N/A** — 모바일 민감정보 surface 없음. 웹은 공용 PC 우려 환경에서 **무활동 타임아웃 재마스킹**으로 대응 — device-context 3.)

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
      "success": true,
      "node_id": "node-0003",
      "reason": "",
      "commission_id": "01J8…"
    }
    ```
    > **⚠️ 필드명 정정(2026-07-28):** 본 절은 오래도록 `ok`/`error` 로 표기했으나 **구현은 처음부터 `success`/`reason`**이다(`ws_hub.go CommissioningResultMsg` · `events.proto CommissioningResultEvent`). 코드 정본 원칙(커밋 `7202462`)에 따라 문서를 실제 wire 형식으로 정렬한다. 아래 서술의 `ok === true` 는 `success === true` 로 읽는다. `commission_id` 는 2026-07-28 가산 — 요청 상관관계용이며 `POST /api/devices/commission` 의 `202` body 값과 매칭한다(정본 `svc-matter.md DM2 §1-1`).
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
*   aib-auth Browser SDK OAuth(ID/PW — ID=username, v0.17.0) 로그인 + MFA/패스키. **강인증 개인 단말이므로 critical 승격 가능** — `/auth/token/elevate`(PASSWORD/MFA/PASSKEY) → 5분 `omnihub:critical`(토픽 4). 공용 월패드와 달리 **전용 라우팅/페이지** 사용(월패드의 단일 캔버스·모달 제약 없음).
*   scope 기반 조건부 렌더: `omnihub:resident`=사용자 대시보드 · `admin:*`=관리 패널 추가 노출 · critical 컴포넌트는 승격 전 비활성.
*   **전역 critical 승격 인터셉터 (2026-06-20 확정)**: critical 작업(공간/기기 삭제 M3·M4, 확장 remove M9, 게스트 PIN M11)이 여러 라우트에 흩어져 있으므로, 승격 플로우를 **API 클라이언트 계층 단일 인터셉터로 중앙화**한다. 어떤 액션이든 백엔드가 `403 critical-required`(또는 승격 토큰 만료)를 반환하면 → 인터셉터가 **승격 모달**(PASSWORD/MFA/PASSKEY)을 자동으로 띄우고, 성공 시 **원래 요청을 자동 재개**한다. 각 페이지는 승격을 따로 구현하지 않고 호출만 한다. 셸 헤더에 승격 활성 시 **5분 카운트다운 배지**(잔여 시간 가시화·만료 임박 경고)를 표시한다. (PIN 승격 불가 — v0.11.0.) **✅ 구현 2026-06-29**: aib-auth SDK 빌트인 step-up — `AuthClient({onStepUp})` + `fetchWithStepUp`(api.ts 전 REST 호출)이 403 `insufficient_scope` 를 가로채 **모달(`StepUpModal`·PASSWORD/MFA)→`elevate`→원요청 1회 재시도**를 자동 처리. 게이트웨이 `authorize()`가 critical 403 에 `WWW-Authenticate: Bearer error="insufficient_scope", scope="omnihub:critical"` 챌린지 발행(critical 만, resident 등 baseline 결여는 미발행). ⚠️ **cross-origin 필수 전제(핫픽스 2026-06-29)**: gateway `withCORS` 가 `Access-Control-Expose-Headers: WWW-Authenticate` 를 설정해야 브라우저가 이 챌린지 헤더를 JS(SDK)에 노출한다 — **누락 시 `fetchWithStepUp` 이 챌린지를 못 읽어 승격 모달이 안 뜨고 403 이 그대로 노출**(critical 전건 잠복 브레이크였음, 첫 critical 라이브=확장 추가에서 발견). **✅ 카운트다운 배지 구현 2026-06-29**: 셸 헤더 `ElevationBadge`(`elevation.ts useElevationSeconds`) — 승격은 SDK 내부 `elevate`가 스토리지 토큰을 단기 승격 토큰으로 교체(`ElevateTokenResponse.expiresIn`)하므로, 배지는 스토리지 토큰을 **1초 폴링·디코드**(AuthContext.token 은 로그인 시점 고정이라 승격 미반영). 승격 마커=토큰 `scopes`에 `omnihub:critical` 포함(평시 토큰 부재), 잔여=JWT `exp`(만료=승격 창 종료, 지나면 배지 자동 숨김). "5분"은 하드코딩 아님 — `exp` 실측(aib-auth TTL 변경에 자동 정합). ≤60s = amber 경고 펄스. **잔여=패스키 승격(WebAuthn)·인-모달 오류 재시도**.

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

#### 5-ui) 확장 전용 UI — 사용자 표면 (D32, 2026-07-16 확정 · ✅ 구현·라이브 E2E 2026-07-17)

> **라이브 E2E ✅(2026-07-17, 실키 kma)**: Playwright `e2e/user/ext-ui.spec.ts`(web-user) — 내비 '날씨' 진입점·홈 glance 카드·`/ext/kma` 풀페이지(실황 실데이터) + redis 이벤트 주입→WS `ext_state_changed`→무리로드 refetch(페이지·홈 카드 동시 갱신, 센티널 -88.8°C). 값 단정은 데이터-불가지(실황이 수시로 덮어씀 — whole-snapshot REPLACE). 시드-스택 회귀 22/22 무손상. ⚠️ 재시드 캐비엇: `AddCatalogEntry`=insert-only라 기존 엔트리에 ui 를 더하려면 Remove(critical)→재적재.

> **구현**: `@omnihub/ui` `extUI.tsx`(위젯 4종 렌더러·`formatExtTemplate`·`ExtPageView`) + `wsRouter onExtState` · web `ExtUIContext.tsx`(**발견** = `GET /api/extensions` running 필터 → 확장별 `GET /api/extensions/{name}/ui` 프로브(404=미선언 제외), **라이브** = `extensions_changed`→재발견·`ext_state_changed`→해당 확장 단건 refetch — 내비·홈 위젯·풀페이지가 공유하는 단일 소스) · `routes/ExtensionPage.tsx`(`/ext/:name`, 미가용 시 폴백 안내) · `components/ExtGlanceRow.tsx`(홈 기기 패널 상단 스트립, 카드 클릭=풀페이지) · Shell 내비 동적 진입점 · `app.css` `.extui-*`/`.ext-glance-*`. 백엔드 = gateway `extUI`+`startExtStateChangedConsumer`(extensions.go), supervisor `validateExtUI`(manifest_validate.go). 검증 = go test·vitest·3종 tsc+build 전건 통과.

admin 설정 표면(위 5), 불변)과 별개로, 확장이 manifest `ui` 블록(`extension-contract.md §3.1`)을 선언하면 **일반 세대원용 전용 화면**이 생긴다. 방식 = **선언적 UI**: 확장은 위젯 스키마만 선언하고 렌더 코드는 전부 1st-party `@omnihub/ui` 렌더러(확장 공급 마크업/JS 금지 — 수동 entry JSON 경로의 미검증 이미지와 결합 시 SPA origin 토큰 탈취 표면, §11-5 ① trust 경고와 같은 위협 축).

*   **표면 2개**: ① **풀페이지 라우트 `/ext/{name}`**(resident — 인증 셸 라우트) = `ui.page[]` 위젯 세로 스택. ② **홈 2-pane glance 위젯**(`ui.home_widget` 선언 시, 위젯 1개) — 카드 클릭 시 `/ext/{name}` 이동. 상단 내비에 **enabled+ui 선언 확장의 진입점**(disabled/removed = 미노출, 직접 URL 접근 = 폴백 안내).
*   **위젯 4종(MVP)** = `text`·`stat`·`list`·`chart`(슬롯 내 배열 한정 — 서버 시계열 이력 없음). unknown 타입 = `text` 폴백(graceful degrade). 규격 정본 = `extension-contract.md §3.1 ui`.
*   **데이터 = `GET /api/extensions/{name}/ui`**(resident) 단일 fetch — 응답 `{ui, slots:{<slot>:{…}}}` = manifest ui 블록 + 슬롯별 `state:ext:{name}:{slot}` `HGETALL` 1-hop. **`GetConfig` 미사용**(env 자격증명 비노출 — 최소권한). 라이브 갱신 = **WS `ext_state_changed {name}` signal-only**(§3) → 열린 화면 refetch. Gateway가 `event:ext:*` PSUBSCRIBE 로 중계(확장 top-level `events[]` "구독만·무파싱 상태 갱신 신호" 의미 정합, `rules_updated`→`automation_rules_changed` 동형 패턴).
*   **read-only 불변식**: 확장 UI 에서 확장 툴 직접 실행 금지 — enable=무승격 인가의 전제("확장은 결과적 행위를 직접 못 일으킴", `extension-lifecycle.md §4`) 보존. 액션은 chat→Agent 툴 경로로 유도(chat-centric IA 정합). 이 불변식을 깨는 UI 액션 도입 시 enable 인가 재검토 필수.
*   정본 = DESIGN.md D32(결정 이력) · `extension-contract.md §3.1`(ui 스키마) · 본 절(웹 표면·데이터 경로).

### 6) Agent Chat 콘솔 — 웹의 중심 IA (chat-centric, 2026-06-20 확정)
데스크톱 사용자의 **자연어 제어 = 에이전트 시스템 핵심 가치**이므로, 웹은 chat을 곁다리 패널이 아니라 **정보구조의 중심 스파인**으로 둔다(GitHub Copilot Chat·Linear 어시스턴트 계열). 월패드의 "대시보드 우선 + 좌측 chat 열"(§2)과 달리, 웹 홈은 **대화 흐름 자체가 제어판**이다 — 답이 텍스트로만 오지 않고, 기기 카드·자동화 제안이 **대화에 인라인 액션 카드**로 박혀 즉시 재조작된다(공유 chat WS 프로토콜 §3 재사용).
*   **인증 = 개인 OAuth 세션 신원 그대로**(월패드와의 결정적 차이). 월패드 chat은 공용 단말이라 **발화자 식별용 PIN 위임**(`auth.md §2.9`, §4)을 거치지만, **웹은 이미 aib-auth Browser SDK 개인 로그인 세션**이므로 PIN 위임이 불요하다 — 로그인 사용자 신원이 곧 발화자다. OTT 발급(`POST /idp/auth/ott/issue`)도 autoGrant·PIN 경유 없이 **본인 세션 JWT**로 직접 수행한다.
*   **인라인 액션 카드 = 기존 설계 조각 재사용**. 대화 흐름 안에 들어가는 카드는 신규 컴포넌트가 아니라 `@omnihub/ui` 공유분이다: 기기 제어 위젯(§8 ICD 롤백 상태머신)·자동화 제안 수락/거절 카드(§2-1). chat 발 제어도 `device_state` 실시간 푸시(§3)로 동일 카드·관련 뷰와 양방향 동기화된다.
*   **관리(M*)·표 중심 작업은 chat 스파인 밖**. 대량/설정성 작업(공간·기기 할당·확장·세대·리포트)은 대화로 풀기 부적합하므로 **별도 `/admin/*` 전용 라우팅**(§11-1)에 둔다 — 웹 IA = "chat 홈 + 관리 라우팅" 하이브리드.
*   **홈 = 2-pane (chat 스파인 + 상시 기기 패널), 2026-06-20 확정**. 순수 대화형은 "조명 목록 좀 훑자" 같은 일상 동작에 발화를 강요해 피로하므로, 홈을 둘로 나눈다 — **한쪽 chat 스파인**(자연어 제어·인라인 액션 카드), **반대쪽 상시 기기/공간 패널**(공간 탭 + 기기 카드, 클릭으로 직접 제어). 두 pane은 **양방향 동기**: chat 발 제어가 패널 카드를 갱신하고(`device_state` §3), 패널 클릭 제어도 동일 §8 ICD 롤백 위젯을 거친다. "보고 클릭"과 "말하기"를 모두 1급으로 둔다. (**단말 성격별 분기** — 웹=2-pane chat 스파인+상시 기기 패널(개인 단말), 월패드(§2)=제어 풀 캔버스+chat 호출 드로어(공용·PIN 인증형); 가족/시스템 상태는 웹=셸 전역·`/admin`, 월패드=헤더·설정 모달로 분산.)
*   **기기 패널 표현 = 카드 그리드(MVP 출시), 평면도는 구현 이연(설계 ✅ §13)**. 패널의 1차 표현은 **공간 탭 + 역할별 기기 카드 그리드**(클릭 제어, 조밀·직접적)로 둔다. "아파트 평면도에 기기를 공간 배치로 표현"하는 안은 매력적이고 **이후 §13에서 설계가 ✅ 완결**됐으나(레이어드 렌더·기하 B·줌 드릴다운), ① 평면도 기하(방 폴리곤·기기 좌표) 데이터가 MVP 백엔드엔 아직 없고(`GET /api/spaces`={id,name}뿐, §5 — gateway.db v2 신설 필요), ② `/admin/spaces`(M3)에 배치 오서링 UI가 새로 필요하며, ③ 좁은 패널 폭(≥1024px의 ~42%)에서 전체 평면도는 개별 기기 핀이 과소(過小)해지는 부담이 있어 — **구현은 post-MVP로 이연**한다(MVP 출시 동결=그리드). §13 설계 방향은 "전체 평면도=방 선택 내비(상태 틴트·기기수 배지) → 방 상세=조작면(줌 평면도 핀 또는 그리드 폴백)"로 **개요 스케일과 조작 스케일을 분리**해 과소화를 회피하고, 오서링은 풀 CAD가 아닌 **템플릿 선택 또는 방·벽 작도(geometry JSON) + 기기 핀 드래그**의 경량 온램프로 한다(이미지 업로드 폐기 — JSON 전용 §13-1). 좌표 미설정 기기는 그리드로 graceful degrade. (범위·상태 정본=§11-9 원장, 상세=§13.)
*   **웹 평면도 surface = 기기 패널 내 뷰 토글(그리드 ⇄ 평면도), ✅ 확정 2026-06-29**: 평면도 enhancement ship 시, 우측 기기 패널 **pane-head에 [그리드|평면도] 토글**을 둔다(**그리드=기본값**). **평면도 모드 = 패널 풀높이 단일 뷰** — 좁은 패널(≥1024px의 ~42%)에서 개별 핀 과소화를 풀높이 확보로 완화한다. **대안 폐기**: ① 상단 개요 스트립 상시병치 = 전체 평면도가 너무 작아 핀 탭 곤란, ② 전용 라우트 풀 평면도 = §13상 "풀=월패드 몫·웹=개요 보조"와 상충(웹 2-pane chat 스파인과 분리 안 됨). **렌더 = §13-6 3소스 합성**(방 폴리곤 `plan.json` + `device_placement` x/y + 아이콘 canon) · 방 채움 = 그 방 기기 on/off 집계 **상태 틴트**(glanceable) · 핀 색 = `device_state`. **상호작용**: 방 클릭=해당 공간 선택(그리드로 토글 시 그 공간 카드 표출) · 핀 클릭=간단기기 **토글**(§8 낙관/롤백 위젯 재사용)·복합기기 **카드 오픈** · **미배치(좌표 미설정)·평면도 미작성 = 그리드 폴백**(토글 비활성/숨김 + 힌트). **live-bound**: `floorplan_changed`(기하 refetch §13-6)·`device_state`(상태). 렌더 코어는 `@omnihub/ui FloorplanView` 프리미티브로 두어 월패드 풀 버전과 공유(§11-11·§13). 구현은 post-MVP(§13 잔여 렌더 surface 트랙).
*   **복합 기기 제어 표면 = 카드 클릭 → 상세 열기(2단 구조), ✅ 확정 2026-08-21**. 카드 그리드는 **glanceable 개요**로 유지하고, 능력이 여러 개인 기기의 조작은 **카드를 열어서** 한다. 근거 = ① 본 §11-6 평면도 상호작용 사양이 이미 "핀 클릭 = 간단기기 **토글** · 복합기기 **카드 오픈**"으로 같은 2단 구조를 확정해 뒀다 — 그리드에 일반화하는 것이지 신설이 아니다. ② 웹 기기 패널은 ≥1024px 의 ~42% 폭이라 카드마다 슬라이더 2~3개를 얹으면 개요 성격이 무너진다(카드 인라인 확장안 폐기 사유). **간단/복합 판정 = 능력(클러스터 존재) 파생**, `device_type` 하드코딩 목록 아님 — 카드가 이미 `has(6,'onOff')` 로 `controllable` 을 파생하는 방식과 동형. cl 6 **뿐인** 기기(주방등·현관등)= 인라인 토글로 끝, cl 8·768·513·258·257·129 중 하나라도 있으면 = 상세 보유. **상세 안의 컨트롤 = 능력별**: 8 디밍 슬라이더 · 768 색온도 · 513 목표온도 스텝퍼+모드 · 258 위치 슬라이더 · 257 잠금/해제 · 129 개폐. **인가 = 전건 `omnihub:resident`**(§5 라우트 표 `POST /api/devices/control`) — 도어락 잠금/해제 포함. critical 은 기기 **삭제**·게스트 PIN 뿐이라 상세에는 승격 지점이 없다. **상태 머신 = §8 재사용**(낙관 반영 → PENDING 중 조작 잠금 → `device_state` 확정 → 타임아웃 롤백). §8 은 이미 "스위치, 슬라이더, 제어 버튼 영역"의 PENDING 잠금을 규정하고 있었고 `createDeviceStore`·`POST /api/devices/control` 도 기구비 — **미구현이던 것은 그 사양을 소비하는 위젯뿐**이다. **R1 적용(파생, §11-11)**: 능력→컨트롤 매핑과 위젯은 `@omnihub/ui` 에 **dumb/controlled**(state in / intent out)로 공유하고, **표면 셸**(모달·드로어·시트)은 각 앱이 소유한다 — 소비자 3곳의 폭·맥락이 다르기 때문(웹 홈 그리드 ~42% pane · 웹 chat 인라인 액션 카드 · 월패드 풀캔버스 그리드+평면도 핀). **⚠️ 원장 정합**: §11-9 "기기 표현 — 카드 그리드 ✅ MVP" 의 ✅ 는 **on/off 까지**였음이 본 확정으로 명확해졌다 — §8 이 규정한 슬라이더·제어 영역은 미구현이었다. 원장에 본 항목을 별행으로 추가한다.
*   **웹 구현 완료(2026-08-21)**: 공유 = `@omnihub/ui` `deviceCapabilities.ts`(검출·intent 인코딩)+`DeviceDetailView`(dumb) · 웹 = `DeviceDetailModal`(셸)+`DevicePane` 배선 · 스토어에 `getPending()`/`useDevicePending` 추가(§8 잠금의 관측 지점). **카드 컴포넌트는 무변경** — 클릭 진입점을 웹 래퍼(`.dev-card-slot`)에 두어 월패드 그리드에 전파되지 않게 했다. 평면도 핀도 사양대로 분기(복합=상세, 간단=토글). 시드 15대 분류 실측: 상세 6(거실등·안방등·에어컨·전동블라인드·도어락·급수밸브) / 인라인 토글 9.
*   **월패드 구현 완료(2026-08-21)**: 같은 공유 본문에 **셸만 다르게** 씌웠다 — `DeviceDetailSheet`(중앙 시트, 터치 치수: 슬라이더 트랙 32px·버튼 min-height 52px·본문 글자 확대). 진입점도 웹과 동형으로 월패드 래퍼(`.wp-card-slot`)가 갖고 카드 컴포넌트는 무변경. 평면도 핀 분기도 동일(복합=시트, 간단=토글). **공용 단말 전용 = 무활동 60초 자동 닫힘**(열어둔 채 자리를 뜨면 다음 사람에게 남는다 — chat 드로어 타임아웃과 같은 취지 §2-1). Esc 대신 배경 탭·닫기 버튼이 1차 수단(키오스크엔 키보드가 없다).
*   **⚠️ 월패드 도어락 — 새로 생긴 무PIN 표면(2026-08-21, 결정 필요)**: 도어락은 `cl 6` 이 없어 카드 토글 대상이 아니었고, 그래서 **월패드에서 도어락을 제어할 방법이 여태 없었다**. 상세를 얹으면서 처음으로 열린다. 인가 자체는 정합이다 — 잠금/해제는 `omnihub:resident`(critical 은 게스트 PIN·삭제뿐, D9 §2)이고 월패드 baseline 이 신원-매핑으로 그 scope 를 받는다. 다만 **월패드는 공용·무인증 단말**이라, 실내에 들어온 사람 누구나 현관을 열 수 있게 된다(월패드는 실내 설치라 "이미 안에 있는 사람"이 위협 모델이지만, 방문객·미성년자·침입 후 상황을 포함한다). **결정 = ③ 현행 유지(게이팅 미도입, ✅ 확정 2026-08-21).** 월패드는 실내 설치라 위협 모델이 "이미 안에 들어온 사람"이고, 잠금/해제는 D9 §2 가 이미 거주자 계층으로 분류한 작업이다(critical 은 게스트 PIN·삭제뿐). 검토한 대안 = ① 월패드에서만 `lock` 능력 숨김 ② 해제만 chat PIN 위임 재사용 — 둘 다 **미채택**. 따라서 월패드 도어락은 baseline(무PIN) 제어 대상이며, 이 판단이 뒤집히면 ②가 복귀 지점이다(chat PIN 경로가 이미 있어 배선만 하면 된다).
*   **⚠️ 제어 경로 제약 2건(라이브 실측 2026-08-21, 설계 제약으로 확정)**:
    1. **속성쓰기는 프론트에서 닿지 않는다.** WS `type:control`·`POST /api/devices/control` 은 둘 다 **InvokeCommand 전용**이라, Thermostat 절대 setpoint(`occupiedCoolingSetpoint`)·모드(`systemMode`)·FanControl 처럼 **WriteAttribute** 로 제어하는 것들은 프론트가 못 바꾼다(agent 는 `WRITE_ATTR` 경로로 가능). → 온도조절은 표준 **명령**인 `setpointRaiseLower` 기반 ± 스텝퍼(0.5°C)로 구현하고, **모드는 표시만** 한다. 절대 지정·모드 전환이 필요해지면 gateway 제어 라우트에 write 를 추가하는 별도 트랙.
    2. **꺼진 기기의 밝기·색온도는 조용히 무시된다.** `moveToLevel`·`moveToColorTemperature` 는 `optionsMask`/`optionsOverride`=0 이면 Matter `executeIfOff` 기본값에 따라 off 기기에서 무동작인데, **서버는 `ok:true` 를 돌려준다**(실측: 거실등 off → 두 명령 모두 ok·무변화, on 전환 후 반영). 낙관/롤백이 이를 "응답 없음"으로 표시하게 두지 않고, `REQUIRES_ON` 으로 **조작 자체를 잠그고 사유를 밝힌다**("켠 뒤에 조절할 수 있습니다"). executeIfOff 를 강제해 "밝기를 만지면 켜진다"로 만드는 선택지는 **사용자가 지시하지 않은 전원 조작**을 끼워 넣게 되므로 택하지 않았다.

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
*   **상태 소유 모델 = 전역 스토어 + 위젯 controlled (A, 확정)**. 같은 기기가 인라인 카드·패널 카드·스크롤백 등 N곳에 동시 렌더되므로, §8 상태머신·값을 **단일 전역 스토어**가 `node_id:ep:cl:attribute` 복합키로 소유한다(cl 포함 — 2026-06-30 웹 구현 반영, §3 주석. 구 `node_id:ep:attribute`는 클러스터 충돌로 폐기). 각 키 = `confirmed`(마지막 `device_state` §3)·`optimistic`(조작 직후 선반영)·`prevValue`(롤백 타깃) + 상태(IDLE/PENDING/ROLLBACK)·타임아웃 핸들. **키는 attribute 단위, 카드는 device/endpoint 단위** — 디밍 조명 카드 1개 = `onOff`+`level` 두 키를 집약 렌더(pending도 attribute별). **§8 위젯은 상태를 직접 소유하지 않고**(controlled) 스토어 상태를 받아 그리며 조작은 의도(intent)만 방출 → 같은 키를 보는 모든 카드가 동시에 PENDING/롤백을 표시한다.
*   **항목 3 연쇄(의식적 확정)**: 위 controlled 모델에 따라 **스토어 인스턴스는 웹 앱이 소유**하고, `@omnihub/ui`의 §8 위젯은 **dumb/controlled 컴포넌트(state in / intent out)**로 export한다(위젯 내장 싱글톤 스토어 안(B) 폐기). **단 §8 상태머신 로직 자체(낙관·롤백·타임아웃)는 `@omnihub/ui`의 headless 스토어 팩토리로 공유**하고 각 앱이 인스턴스화해 자기 WS·셸에 배선한다(항목3 R1 — *로직 공유 / 인스턴스 앱 소유*, 재구현 아님). 항목 3 패키지 경계 설계는 이 결정을 전제로 한다.
*   **② 두 동기 경로 명시 (확정)**. "양방향 동기"는 단일 메커니즘이 아니라 두 경로다. **(가) 직접 조작**(패널 카드 클릭·인라인 카드 토글) = 클라 optimistic 순간 있음 → §8 PENDING(선반영)→타임아웃/롤백 가동. **(나) 자연어 명령**("거실 불 꺼줘") = 클라가 의도 파싱 안 하므로 **optimistic 순간 없음** → 카드 `IDLE` 유지, 진행 표시는 **chat 스트리밍 인디케이터("에이전트 작업 중…")**에 귀속, 실제 값 변경은 agent 실행 후 `device_state`(§3) 도착 시 `confirmed` 갱신으로 eventual 반영. 분해는 두 경로를 별개로 다룬다(§8 머신은 (가)에만 적용).
*   **③ 스크롤백 인라인 카드 = live-bound (확정)**. 인라인 카드도 동일 controlled 위젯이라 같은 스토어 키를 구독한다 → 과거 발화의 카드도 이후 `device_state`로 갱신된다("같은 기기는 어디서 보든 같은 상태"를 스크롤백까지 보장). 불변 텍스트 히스토리 안에서 액션 카드만 live 상태를 반영(frozen snapshot 안 폐기). A(단일 스토어)의 일관된 귀결.
*   **④ 인라인 카드 트리거 프로토콜 = chat 스트림 `done` 메시지가 구조화 ref 운반 (확정 2026-06-30, A1+B1)**. 카드가 chat에 박히는 신호는 **agent가 권위**다 — 토큰 스트림(텍스트)과 분리해 **턴 종료(`done`) 메시지에 두 배열을 동봉**한다: `device_refs: [{node_id, ep}]`(이번 턴에 agent가 제어·조회한 기기) + `suggestions: [{id, text}]`(이번 응답이 제시하는 자동화 제안). 프론트는 텍스트 버블 직후 **device_refs→DeviceControlCard, suggestions→SuggestionCard**를 `InlineActionSlot`에 렌더한다. **와이어**: `agent.proto ChatResponse`에 `repeated DeviceRef device_refs` + `repeated Suggestion suggestions`(done=true 프레임에만 채움) → Gateway WS chat 메시지 JSON에 `device_refs`·`suggestions` 패스스루 → `@omnihub/ui WSChatMsg`에 `device_refs?`·`suggestions?` 가산. **카드 동작**: DeviceControlCard=§8 controlled 위젯(전역 스토어 구독, 직접 토글은 (가) optimistic·자연어 결과는 (나) device_state eventual) / SuggestionCard 수락=`POST /api/automation/suggestions/{id}/approve`·거절=agent `dismiss_suggestion`(또는 동등 REST). **§485 전역 토스트 레인의 `automation_suggestion`→카드 항목은 본 결정으로 대체**(제안=proactive 푸시가 아니라 chat 턴 in-band — agent의 현 대화형 제안 모델과 정합). proactive 제안 푸시(B2)는 後 셸 토스트 레인 ship 시 별도 채널로 재검토(선결 아님).

#### 대화 이력·세션 (항목 5 — D29, 확정 2026-07-01)

현재 `ChatPane`은 **라이브 세션 전용**이다 — `SESSION_ID = "web-{crypto.randomUUID()}"`(로드마다 새로 생성)이라 새로고침 시 같은 thread 재개조차 못 하고 `MessageStream`은 WS 토큰만 누적(휘발). 대화는 Agent checkpoints에 durable 저장되나(`thread_id="{user.id}:{session_id}"`, 정본 `svc-agent.md` 대화 이력·`DESIGN.md D29`) 웹 표출 경로가 없었다. **B안(세션 목록 포함) 확정** — 과거 대화 여러 개를 열람·전환.

*   **세션 영속** — `SESSION_ID`를 `localStorage`에 지속(새로고침 시 같은 thread 재개) + **[새 대화]** 버튼으로 명시적 신규 세션(신규 UUID 발급·localStorage 갱신). 구 "로드마다 랜덤" 폐기.
*   **이력 복원** — `ChatPane` 마운트 시 `GET /api/chat/history?session_id=현재`(`svc-gateway.md` 대화 이력) → `MessageStream`을 `[{role, content, ts}]`로 초기 하이드레이트한 뒤 WS 라이브 토큰을 이어붙인다. **복원 범위 = 텍스트 버블**; 과거 턴의 인라인 액션 카드(항목④)는 라이브 `done` 프레임 산물이라 이력 복원엔 재구성하지 않는다(스코프 밖 — live-bound 원칙 ③은 현 세션 이후 도착분에만 적용).
*   **세션 목록 드로어(`SessionDrawer`)** — `GET /api/chat/sessions` → `[{session_id, last_active_at, preview}]`을 최근순 렌더. **자동 세션 제목 = `preview`**(마지막 메시지 요약, 사용자 지정 제목 미도입). 항목 클릭 → `SESSION_ID` 전환 + 이력 복원(위). 현재 세션 하이라이트.
*   **본인 격리 = 백엔드 처리, 프론트는 `user_id` 미전송** — Gateway가 토큰 `user.id`를 Agent 요청에 서버측 주입(D29 §29.1·`svc-gateway.md` 본인 격리). 프론트는 세션 목록·이력을 **자기 것만** 수신하므로 클라 필터 불요.
*   **보존 표기 없음** — 365일 cleanup으로 소멸하는 오래된 세션 안내 UI는 두지 않는다(D29 결정).

**컴포넌트 트리 갱신**(항목1 트리에 가산):
```
ChatPane
├─ SessionDrawer   ← 세션 목록(GET /api/chat/sessions) + [새 대화]      (신규 · D29)
├─ MessageStream   ← 마운트 시 GET /api/chat/history 하이드레이트 + WS 라이브   (개편 · D29)
│  ├─ MessageBubble / InlineActionSlot  (기존)
└─ ChatInput
```

> 정본: `DESIGN.md D29`(결정) · `svc-agent.md`(RPC `ListChatSessions`·`GetChatHistory`) · `svc-gateway.md`(라우트 `/api/chat/sessions`·`/api/chat/history`). 상태 = ✅ 구현 완료(2026-07-01, `components/ChatPane.tsx`·신규 `components/SessionDrawer.tsx`). tsc·vite build 통과, 라이브 E2E 는 dev 시드 자격 부재로 이연.

### 6-b) 본인 계정·보안 self-service (`/profile`, U12 — 2026-06-20 확정)
거주자 본인의 계정 자격(비밀번호·MFA·Passkey·PIN)을 `/profile`의 **계정·보안 섹션**에서 self-service로 관리한다. §11-3 "계정 라이프사이클=aib-auth 도메인" 원칙을 지켜 **웹은 진입 UI만 제공하고 로직은 aib-auth에 위임**한다(M6/7 프로필 위임과 동일 패턴):
*   **계정 자격 전부 Browser SDK 메서드로 위임 확정(2026-06-21 SDK 확인)** — Gateway 엔드포인트 불요:
    | 기능 | Browser SDK 메서드 |
    |---|---|
    | 비밀번호 변경 | `changePassword({currentPassword, newPassword})` |
    | **PIN 등록/수정** | **`setPin({currentPassword, newPin})`** → `PUT /auth/me/pin`(주 암호 인증 + 4~6자리, 브루트포스 잠금 해제) |
    | MFA 설정/해제/상태 | `setupMFAInitiate/Verify` · `disableMFA` · `getMFAStatus` |
    | Passkey 등록/삭제 | `passkeyRegisterInitiate/Verify` · `deletePasskey` |
*   **PIN의 의의**: 월패드 chat 발화자 식별(§2.9)·§9-A 민감정보 잠금해제에 쓰이며 aib-auth가 검증(`IssuePinToken`). **PIN 미등록자는 월패드 chat·민감정보 해제 불가**. **등록 = 전원 self-service(확정 2026-06-30)**: PIN 은 본인만 설정 가능(관리자 대리 불가 — 관리자는 초기화만, auth.md §2.9)이므로, **관리자 본인 포함 모든 세대원이 각자 `/profile`(U12) `setPin` 으로 직접 등록**한다. setup 마법사는 **인라인 등록 스텝을 두지 않고 완료 화면(step6)에서 안내 문구로 유도**한다(전원 각자 등록 필요 — 마법사 운영자=관리자 1인뿐이라 타인 PIN 대리설정이 원천 불가). (PIN-set forward-spec 해소 — SDK `setPin` 직사용.)
*   **Passkey 등록 UI(§6 미결)**도 SDK `passkeyRegisterInitiate/Verify`로 backed → 본 섹션에 귀속(항목4).
*   **범위 = 본인 자격만**(self). 비밀번호·PIN 등 자격은 admin도 타인 것을 설정하지 않는다(M6/7 caregiver는 profileData 한정 — 자격≠프로필). 의존 구성원(아동) 자격 대리설정이 필요하면 별도 항목(현재 미설계).

**✅ `/profile` 화면 구현 설계 확정 + 구현 완료(2026-06-30, `routes/Profile.tsx`) — U6(본인 profileData)+U7(메신저)+U12(계정·보안) 묶음 4섹션:** (프로필 폼은 M6 와 `components/profileForm` 공유 추출 — `MembersAdmin` 도 동 모듈 소비로 리팩터·중복 0. tsc·vite build 통과, 라이브 E2E 는 dev 시드 자격 부재로 이연.)
*   **① 신원**: 이름 편집 = `updateMe({name})`(top-level User, 미러 무관·self). 로그인 아이디(username) = **read-only 표시**(v0.17.0 식별자, 가입 시 확정·불변). 이메일(연락·복구용) = **read-only 표시**(self 변경 경로 부재 — SDK `updateMe`·aib-auth `PATCH /auth/me` 모두 email 미포함; 변경은 admin 이 M6 `updateUserEmail`, v0.16.0).
*   **② 프로필(U6)+③ 메신저(U7)**: M6 의 **5레이어 폼을 공유 컴포넌트로 추출**(현 `MembersAdmin.tsx` LAYERS·hydrate·buildProfile → web `components/` 공유, 중복 0)해 재사용. 메신저(account_telegram/discord)는 M6 와 동일하게 profileData ⑥ 레이어로 포함. **쓰기 = Gateway `PUT /api/member-profiles/me`**(self scope-gate + **미러 write-through**) — SDK `updateMe(profileData)` 는 미러(`state:home:profiles`) 미갱신이라 Agent 미독 → 불채택. 읽기 = `GET /api/member-profiles/me`. **민감정보(🔴 레이어5) = 본인이라 auto-revealed**(§9-B, 개인 단말) — 공유 폼의 `revealSensitive` prop 으로 M6(게이트)↔/profile(자동) 분기.
*   **④ 계정·보안(U12)**: 위 표 SDK 직접. **`deletePasskey` 는 OTT 선발급 필요** — `issueOneTimeToken({scope:'tmp:auth:account:execute'})` → `deletePasskey(passkeyId, ott)`. 패스키 목록 = `getMFAStatus().passkeys`.
*   **self-delete 제외(2026-06-30 결정)**: 본인 계정 삭제(`deleteMe`)는 미포함 — 세대원 계정 생명주기는 admin M6 담당(자가삭제=운영 혼란·마지막 admin 잠금 위험). §11-6-b 범위는 비번·MFA·Passkey·PIN 자격 관리로 한정.
*   **데이터 일관**: name·username·email 표시는 `AuthContext`(SDK `getCachedUser`/`fetchMe`) 소스. 저장 후 profileData 는 refetch(M6 ② 패턴). **부팅 세션 복원 = SDK `restoreSession()`**(v0.17.0 — refresh token 이 httpOnly 쿠키라 스토리지로 세션 판정 불가, 서버 왕복 silent-refresh; `/setup` 게이트 동형. 상세 = `auth.md §2.10`).

#### `/automation` 자동화 화면 (§11-2, U4 보기 + U5 편집)

**✅ 설계 확정 + 구현 완료(2026-06-30, `routes/Automation.tsx`) — 폼 기반 규칙 관리(액션 3종 생성·전체 편집).** 자연어 단건 등록은 일반 chat 창이 담당하고, `/automation`은 **폼 경로**(목록·생성·편집·토글·삭제)를 책임진다. proto+agent(Python·DB 마이그 v2)+gateway(Go)+web 5계층. tsc·vite build·go build/vet·agent db 라운드트립·마이그레이션 테스트 통과(라이브 E2E 는 dev 시드 자격 부재로 이연).

*   **목록(U4)**: 규칙당 이름 · `enabled` 토글 · `action_type` 배지(제어/알림/직접제어) · `source` 배지(user 외 — 예측/제안) · `seed` 배지 · 트리거 요약 · 액션 요약 · **작성자/마지막 변경자**(attribution) · [편집][삭제]. resident 게이팅(서버 이중).
*   **생성/편집 폼(U5, 모달)**: 이름 + **동작 유형 선택**(생성만 — 편집 시 고정, 클래스 변경=삭제 후 재생성) + 트리거 빌더 + 액션 3종 분기.
*   **트리거 빌더**(배열=OR, 여러 개 추가): ① **반복**(요일 토글 + 시각 + 간격 + 기간[없음/N회/날짜]) — 간격·기간 없으면 `cron`, 있으면 `rrule`(DTSTART;TZID + RRULE 대문자, 단순화 = 서수·SETPOS 제외) 자동 emit · ② **특정 일시**(`datetime`) · ③ **상태 이벤트**(`event` — source·entity·attribute·comparison·value, `evt:` 접두는 비교 생략) · ④ **부재**(`absence` — entity·window_minutes) · ⑤ **고급**(raw JSON — 미인식 트리거 무손실 보존·복잡 rrule 직접입력). 편집 로드 시 cron(단순형)·datetime·event·absence는 구조화 hydrate, 그 외(rrule 등)는 raw 폴백.
*   **액션 3종 폼**: **제어**(control — 자연어 textarea) · **알림**(notify — severity·audience·template·dedup) · **직접제어**(direct_control — commands[] 빌더: op invoke/write × node·ep·cl·command|attribute·value). 값 검증(트리거·기기 실재·명령)은 **Agent 정본 경로**(chat 도구와 동일)에 위임 → 실패 시 Gateway 400 → 폼이 안내.
*   **작성자 표시·감사(attribution) — 권한 분리 아님**: 단일세대 동등권(누구나 모든 룰 편집·토글·삭제) 보존. `created_by`/`updated_by`(user_id)는 표시·감사 전용. 이름 해석 = `GET /api/wallpad/members`(`{id,name}` resident-gated). 폼 경로만 actor 기록(Gateway가 세션 user_id 전파), chat 생성 룰은 NULL("—"). 정본 = `db-schema.md §3.1`·`svc-gateway.md` 자동화 REST·`svc-agent.md` 규칙 등록 도구.
*   **라이브 갱신**: mutation 후 refetch(낙관 없음) + **여러 화면 실시간 동기화 ✅ 구현(2026-06-30)**: 누군가(다른 탭·월패드·세대원·chat 도구·확장 시드)가 규칙을 바꾸면 모든 열린 화면이 자동 refetch. 배선 = agent `rules_updated` 발행(기존) → Gateway 구독 goroutine(8.2.6)이 `{type:automation_rules_changed}` `broadcastToAll` → `@omnihub/ui onRules` → `/automation` 화면 `load()`. signal-only(floorplan·extensions live-sync와 동형 패턴).

### 7) 라우팅·셸 골격 (2026-06-20 확정)
chat 중심 + 2-pane 홈이 확정되면서 셸은 **얇은 상단 내비**로 정한다 — 홈이 이미 좌우 2-pane이라 좌측 사이드바를 더하면 3열이 되어 chat·패널이 모두 비좁아지기 때문이다.

**반응형 범위 = 데스크톱 고정(≥1024px), 2026-06-20 확정**. 개인 모바일은 별도 Capacitor 앱(§12)이 전담하고 프론트는 최하위 우선순위(CLAUDE.md)이므로, 웹은 **가로 1024px 이상 데스크톱 전용**으로 둔다(2-pane 홈·상단 내비가 가로 폭 전제). 그 미만 해상도는 레이아웃 비보장 — 폰 사용자는 모바일 앱으로 유도한다(폰 리플로우는 §12 모바일 앱과 중복 투자라 배제). 단일 SPA 시절의 `@media` 리플로우 미적용은 월패드(§2-2)와 동일.

**진입·호스팅 (Tyk `/` 디스패처 — 2026-06-22 확정, 정본 `svc-gateway.md` "Tyk Ingress 라우팅 토폴로지")**: Tyk `/`(keyless)는 `web` 정적 컨테이너로 가고, `web`는 **얇은 진입 디스패처**다(§1 "단말=3종 별도 빌드, 런타임 분기 아님" 캐논과 정합). 역할: **(a) 폰 브라우저 → "앱 설치/열기" 인터스티셜**(딥링크/스토어, 위 폰→모바일 유도), **(b) 그 외 → 본 웹 빌드**(아래 라우트 트리, `try_files $uri /index.html` 히스토리 폴백). **월패드(#1)는 별도 빌드라 `/wallpad/` 명시 진입**(UA 스니핑 아님 — 고정 키오스크 정체는 명시가 견고), web 컨테이너가 같이 호스팅. **모바일(#3)은 `/`를 셸로 로드 안 함**(Capacitor 로컬 번들, `/api/*`·`/idp/*`만 호출). 백엔드 경로는 `/api/*`(gateway)·`/idp/*`(aib-auth)로 disjoint라 본 클라 라우트(`/admin/*` 등)와 무충돌. **Stage 1 SPA 골격 구현·검증 완료(2026-06-29)**: `frontend/web` = React Router SPA(`index.html`→`src/app.tsx`) — `/login`(aib-auth Browser SDK `@aiblab/auth-browser-sdk` OAuth+MFA+패스키, 격리 모듈 `auth.ts`) · `/setup`(기존 `SetupWizard` 흡수) · 인증 셸(상단 내비·`admin:*` scope 게이팅·로그아웃)·`/`·`/automation`·`/profile`·`/admin/*`(placeholder). 진입 가드=`GET /api/setup/status`(keyless)→미구성 `/setup`·구성+미인증 `/login`·인증 셸(error 관용). (구 WS/chat 디버그 콘솔 `/debug.html`은 2026-06-29 제거 — WS 푸시 데이터 `innerHTML` 보간 XSS 표면 제거, 디버깅은 운영 SPA·서버 로그로.) **Stage 2 — 2-pane 홈 구현·검증(2026-06-29)**: `/`=홈 2-pane(§11-6) — **좌 ChatPane**(WS chat 스트리밍·토큰 누적) + **우 DevicePane**(공간 탭 + 기기 카드 그리드, 직접조작 낙관/롤백 §8). **셸 단일 `/ws` 소유**(`WSContext`/`WSProvider` — in-band OTT 핸드셰이크: `issueOneTimeToken(tmp:auth:ws:execute)`→`{type:auth}`→`{type:sync}`, ~15분 재인증·재연결). **헤드리스 디바이스 스토어**(`@omnihub/ui createDeviceStore`+`useDeviceStore`, R1 로직공유/앱 인스턴스 — `node:ep:cl:attr` 키(cl 포함, §3 주석)·낙관·롤백·device_state 확정). 직접조작=`{type:control}`(cl6)·자연어=chat. 검증=tsc·vite build·dev 런타임(라우팅 무손상·`/idp/auth/ott/issue` 401 해석). **인증된 happy-path(로그인→홈→WS→기기 데이터) live 검증은 dev 시드 사용자 자격 부재로 이연**(계약은 게이트웨이 소스·SDK `.d.ts` 전건 대조). **잔여**: (없음 — MVP 웹 트랙 완료) **셸 전역 토스트 레인 ✅ 구현 2026-06-30**(§11-7·§485: wsRouter onNotify+commissioning_result · 전역 ToastProvider[active/history/unread·err sticky]·ToastViewport·NotificationBell · 인라인 에러 토스트 전환). (인라인 액션 카드[SuggestionCard/DeviceControlCard]는 ✅ 구현 완료 2026-06-30 — §11-6 ④ A1+B1: agent done 프레임 device_refs/suggestions → ChatPane InlineActionSlot, proto+gateway+@omnihub/ui+web+agent 5계층 / 디바이스 카드 공유 위젯 승격도 ✅ `DeviceCardView` 추출·web `DeviceCard`=어댑터) · **`/automation` 자동화 폼 화면 ✅ 구현 2026-06-30**(§11-2: 액션 3종 생성·전체 편집 + 트리거 빌더 + attribution, proto+agent[DB 마이그 v2]+gateway[PUT/PATCH 분리]+web 5계층) · `/admin/*` 화면 전건 구현 완료(✅ M2 household·M3+M4 spaces/devices·**M6+M7 members**[온보딩·계정 생명주기·프로필 편집 + **관리자 세대원 신원 편집(이름·이메일)·위임 PIN 초기화** — aib-auth **v0.16.0** `admin.updateUserName`/`updateUserEmail`/`resetUserPin`·`getUserPinStatus`, 2026-06-30]·M8 system·M9 extensions·FloorplanView) · **setup REST 전건 SDK/헬퍼 통일 완료(2026-06-30)**: 부트스트랩=`AuthSetupClient('/idp').bootstrap`(구 dead path `POST /api/setup/admin` 정정 — 설계 §11-12 본래 경로) + keystone `authClient.login`(부트스트랩 직후 SDK 세션 확립) + gateway 호출(household·spaces·floorplan·member-profiles)=`api.ts`(fetchWithStepUp·SDK 토큰) + 로그인=`authClient.login` 단일화(raw `/idp/auth/login` 중복 제거) + 자체 `omnihub_token` 폐기(세션=SDK BrowserLocalStorage 단일 소유, step gate=`getCachedUser`) + phantom `POST /api/setup/complete` 제거(`configured`는 status 가 admin·address·spaces 데이터 존재로 파생). 평면도 템플릿 자산 fetch 만 raw 유지(정당). 스텝5 세대원=`authClient.admin.createUser`. tsc·vite build 통과(라이브 E2E 는 dev 시드 자격 부재로 이연).

**라우트 트리** (전용 라우팅, scope 게이팅 — 위 `/` 웹 빌드 하위):
```
/login                     비인증 — aib-auth Browser SDK OAuth 로그인/리다이렉트
/setup                     first-run 전용 — GET /api/setup/status 미구성 시만(M1)

(인증 셸 — omnihub:resident 필수, 결여 세션은 진입 자체 403 §2-1단계)
  /                        ★ chat 홈 = 2-pane (chat 스파인 + 상시 기기 패널)  [U1~U3·U11]
  /automation              자동화 규칙 전체 보기·편집 (단건은 chat, 전체 관리는 라우트)  [U4·U5]
  /devices                 ★ 기기 배정·배치 (resident 가시 — 2026-06-30 /admin/spaces에서 분리)  [M4]
    /devices                 └ 배치 (기본): 도면 backdrop + 핀 드래그·자동배정·라벨수정·미할당 등록 (resident; 기존 공간/평면도 위에 배정만 — 평면도 미작성 시 그리드 폴백·"관리자에게 평면도 요청" 힌트)
    /devices/list            └ 목록: 기기 배정/라벨/삭제 — 평면도 불요(폴백). 배정·라벨=resident, **삭제=critical 승급**(생체/elevate 인터셉터 §11-3, resident가 승급으로 수행)
  /profile                 본인 프로필·민감정보(§9-B Revealed)·메신저 ID self-assert·계정·보안(비밀번호·MFA·Passkey·PIN, aib-auth 위임)  [U6·U7·U12]
  /ext/{name}              확장 전용 UI 풀페이지 (resident — ui.page[] 선언적 렌더, enabled+ui 선언 확장만·read-only)  [§11-5-ui D32]

  (관리 — admin:* 게이트, 표/폼 중심)
  /admin/household         주소·타임존  [M2]
  /admin/spaces            공간·평면도 구조 오서링 (라벨 "공간") [M3 — 기기 배정/배치는 /devices 분리 2026-06-30]
    /admin/spaces            └ 공간 목록: 공간 CRUD(생성·이름변경·삭제) — 방=공간 단위
    /admin/spaces/structure  └ 평면도 편집: 방 작도 + 공간 CRUD(방=공간) — setup-time·드묾(탭 디엠퍼사이즈)
  /admin/members           구성원 프로필·온보딩  [M6·M7]
  /admin/extensions        확장 서비스 설정 (§11-5)  [M9]
  /admin/system            시스템 상태·진단(admin 상세, read-only) — 코어 서비스 헬스·확장 actual/config_version·S2S client 목록(M8)·내 WS 상태
```

**상단 내비**: `홈 | 자동화 | 기기 | 프로필`(전부 **resident 가시**) + **enabled+`ui` 선언 확장의 `/ext/{name}` 진입점**(동적, §11-5-ui D32 — disabled/removed 시 미노출) + `관리▾`(admin:* 보유 시만 노출, 하위 admin 라우트 드롭다운 — household·**공간**(`/admin/spaces`, M3 공간·평면도 구조)·members·extensions·system. **🟢 드롭다운 구현 완료 2026-07-04**: `Shell.tsx` nav-dd(hover/focus-within 개폐, 캐럿 aria-hidden 으로 접근성 이름 '관리' 보존) + 메뉴 정본 `adminMenu.ts` 를 /admin 인덱스와 공유 — admin 하위 화면 어디서든 동급 메뉴 즉시 이동. 인덱스의 개발용 모듈 코드(M2 등) 표기 제거) + 우측에 **서비스 헬스 pill(overall, 거주자 가시)·WS 연결상태 인디케이터·계정 메뉴**. U8 날씨=홈 헤더, U9 미할당 배지·U10 커미셔닝 토스트=셸 전역 WS 소비.

> **★ 기기 배정/배치 = resident 분리, 공간 구조 = admin 큐레이션 (2026-06-30 확정 · ✅ 웹 구현 2026-06-30).**
> **구현**: `routes/Devices.tsx` 신설(`/devices`·`/devices/list` — 배치=PinPlacement·목록=기기 배정/라벨/삭제, resident NavLink) + `SpacesAdmin.tsx` 축소(공간 목록 CRUD·평면도 구조만, admin) + `Shell.tsx` 기기 탭 + `app.tsx` 라우트 + AdminHome 인덱스 정리. tsc·vite build·컨테이너 라이브(`/devices` 200) 검증. 분리 원리 ↓. `/admin/spaces`(구 M3+M4 통합)가 `admin:*` 드롭다운에 묶여 있어, **API는 resident인데 메뉴는 admin**이라 비-admin 거주자가 자기 권한의 기기 배정/배치에 메뉴로 못 닿던 비대칭을 해소한다. 분리 원리: **resident = 기존 공간/평면도 위에 기기를 배정·배치**(`/devices`, 누구나 가시 — `PUT /api/devices/{node}/{ep}`·placement = resident, **삭제만 critical 승급**), **admin = 방(공간)·평면도 구조를 큐레이트**(`/admin/spaces` — 공간 CRUD·방 작도). 모바일 §12-3 A(커미셔닝 직후 즉시 배정, resident)와 일관. **공간 CRUD = nav만 admin 상향한 의도적 "stricter-nav" (2026-06-30 확정 — 옵션 나).** 공간 생성/이름변경의 **API scope는 `omnihub:resident` 유지**(svc-gateway 라우트표·DESIGN §22 거주자 행 무변경 — cascade 없음); 메뉴만 `관리▾`(admin:*)에 두어 **공간 구조 큐레이션을 admin 책임으로** 운영한다. 더 엄격한 UI 게이트가 더 느슨한 API 위에 얹히는 건 보안 손상이 없으며(stricter UI 허용), resident scope 헤드룸은 setup 마법사·잠재 자동화가 소비. (기기 배정/배치는 nav·API 모두 resident로 정합 — 비대칭 해소 대상은 기기뿐이었다.)

**⌘K 커맨드 팔레트 (2026-06-20 확정)**: 셸 전역 단축키. **chat과 역할 분담** — 팔레트=*정밀·결정적(deterministic)* 명령(라우트 점프·특정 기기 즉시 토글·설정 점프, LLM 미경유 즉시 실행), chat=*자연어·모호/복합 의도*(LLM 경유 대화). 명령 레지스트리 + 퍼지 검색은 `@omnihub/ui` 공유 컴포넌트로 두어 월패드/모바일이 선택적 재사용한다. (scope 게이팅 동일 — 팔레트가 노출하는 명령도 보유 scope로 필터.)

**전역 WS 이벤트 레인 (2026-06-20 확정)**: native push 미도입(§12-4)이라 웹 in-app 알림이 유일한 실시간 창구이므로, **셸이 단일 `/ws` 연결을 소유·관리**하고(라우트별 재연결·재핸드셰이크 낭비 방지) 수신 이벤트를 라우트/컴포넌트로 분배한다. 알림성 이벤트는 **셸 전역 토스트 레인**(우상단 토스트 + 종 아이콘에 누적 이력)으로 통합 표출한다 — 라우트를 떠나도 알림이 보존된다. 이벤트별 처리: `commissioning_result`→성공/실패 토스트, `unassigned_changed`→미할당 배지(U9), `device_state`→홈 2-pane 양방향 동기(§11-6), `extensions_changed`→확장 설정 화면 동기(§11-5), `ext_state_changed`→확장 전용 UI(`/ext/{name}`·홈 위젯) refetch(§11-5-ui, 토스트 아님 — silent 동기). (자동화 제안은 셸 토스트가 아니라 **chat 턴 in-band 카드**로 처리 — §11-6 ④ 확정 2026-06-30. 구 `automation_suggestion`→토스트 항목 대체. proactive 푸시는 후속 재검토.) 주기 재인증(§3, ~15분 OTT)도 셸이 단일 관리한다.

> **✅ 셸 전역 토스트 레인 구현 완료(2026-06-30).** 3계층: **(전송)** `@omnihub/ui wsRouter`에 `onNotify` 추가 + `commissioning_result` 명시 라우팅(구 fall-through→chat 누수 차단), `WSContext`가 노출. **(상태)** `components/toast.tsx`를 per-route 로컬 hook→**전역 `ToastProvider`**(WSProvider 안·Shell 위, 라우트 전환 보존)로 승격 — `active[]`(자동소멸: info 3s·success 4s, **err=sticky 수동닫기**) + `history[]`(🔔 종, cap 50, 열면 read) + `unread`. **종 = "놓친 이벤트"만**: `err`(항상) + WS 알림(`push(...,persist=true)`)만 이력·unread 에 적재하고, 자기 작업 확인(일시 info/success)은 viewport 한정(자기 클릭 echo 로 종 오염 방지). **(UI)** Shell이 WS→toast 브리지(commissioning_result 성공/실패)·우상단 `<ToastViewport>`·내비 `<NotificationBell>` 소유. **출처 = WS 알림(현 commissioning_result 1종) + 명령형 `push(kind,text,persist?)`**(전 셸 내부 화면의 작업 실패·확인 통일). 마이그레이션: 구 로컬 `useToasts`/`ToastRail` 소비처(Spaces·Extensions·Household·Members·Profile) + SpacesAdmin 내부 로컬 토스트 2곳 + Automation 작업 에러를 전역 `push`로 전환. **인라인 유지(설계)**: Login·setup(셸/Provider 밖) · 화면 전체 로드 게이팅 에러(예 Household·System 섹션 — 토스트화 시 빈 화면) · 폼 사전검증(formErr 등 필드 인접). 검증=tsc·vite build 통과(라이브 E2E 이연).

**시스템 상태·헬스 이원화 (2026-06-20 확정 — M8 흡수 포함)**: 코어 서비스 헬스는 `GET /api/health/services`(scope=**`omnihub:resident`**, "거주자 상태판")가 정본 — `{ services: {agent,matter,scheduler,gateway,ext-tools,…: bool}, overall: "healthy"|"degraded"|"down" }`(롤업: 필수 3종 agent·matter·scheduler↓=down / 그 외↓=degraded). resident scope 의도를 살려 **이원화**한다:
*   **셸 헬스 pill(거주자 가시)**: 상단 내비 우측 overall 상태 pill(healthy/degraded/down), 누구나 봄. 클릭 시 서비스별 liveness 펼침.
*   **`/admin/system`(admin 전용 상세, read-only)** — **프론트 구현 완료 2026-06-29** (`routes/SystemAdmin.tsx`: 5섹션·섹션별 독립 fetch degrade·수동 새로고침 + 확장 섹션 ③은 WS `extensions_changed` silent 구독으로 라이브 갱신[2026-06-30, M9 동형·read-only]·헬스①·컨테이너②는 WS 이벤트 부재로 수동만): 서비스별 liveness 표 + **crash-loop 텔레메트리(재시작 횟수·마지막 실패·thrashing 배지 — 코어+확장 통합, 설계 확정 2026-06-24 · **백엔드 구현 완료 2026-06-25**)** + 확장 actual/`config_version`(§11-5 `GET /api/extensions`·WS `extensions_changed` 구독) + **S2S client 목록(M8 — gateway+웰패드 1대, secret 비노출 §11-4)** + 내 WS 연결상태. 쓰기 없음(순수 진단). **재시작 텔레메트리 출처 = Docker `RestartCount` (Supervisor read-only inspect → on-demand `GetContainerStatus` RPC → Gateway, 상시 채널·신규 Redis 키 없음, `ipc-contracts.md §8.3`)** — liveness(up/down)는 헬스 pill(resident)이 이미 커버, "thrashing vs 깨끗한 다운" 구분만 여기 admin 상세로 가산. **백엔드 API(구현 완료) = `GET /api/admin/system/containers`**(admin:*) → `{supervisor_reachable, containers:[{name,restart_count,last_exit_code,last_failed_at,state,crash_loop}]}`. `crash_loop=state=="restarting"`(지금 backoff 재시작 중) · `supervisor_reachable:false`면 "Supervisor down" 렌더(watch-the-watcher).

**게이팅 원칙**: ① resident 결여=셸 진입 403, ② admin:* 결여=`관리▾`·`/admin/*` 미마운트, ③ critical은 라우트 진입이 아니라 **액션 시점 5분 승격**(공간/기기 삭제·확장 remove·**확장 수동 add**·게스트 PIN — `/auth/token/elevate` PASSWORD/MFA/PASSKEY, PIN 불가).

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
| 기기 표현 — **카드 그리드**(개요 + on/off 인라인 토글) | ✅ | **MVP** | §11-6·§5 |
| **복합 기기 상세**(카드 클릭 → 열기 · 능력별 컨트롤 · §8 낙관/롤백 재사용 · 표면 셸=앱 소유 R1) | ✅ | **웹·월패드 ✅ 구현**(2026-08-21) · chat 인라인 카드 ⬜ | §11-6 |
| **평면도 공간배치**(레이어드 렌더·기하 B·줌 드릴다운·핀=아이콘+글로우+라벨·gateway.db v2·오서링·아이콘 canon·템플릿) — 월패드 1차 타깃 | ✅ | **post-MVP**(이연) | §13 |

*   **MVP 웹 설계는 닫혔다**: 코드 착수 전 4개 후속 항목(2-pane 분해·`/admin/*`·`@omnihub/ui`·`/setup`)이 모두 ✅. 백엔드 forward-spec ledger는 별도 백엔드 트랙 이관(§11-10 말미).
*   **평면도 = 설계 ✅ 완결, 구현만 post-MVP 이연**(§13 전체 + §13-6 forward-spec 확정). MVP 출시는 카드 그리드로 동결하고 평면도는 순수 enhancement(미설정 세대=그리드 폴백). **설계가 끝났으므로 화면·계약은 §13 기준으로 구현·시각화 가능** — "post-MVP"가 곧 "미설계/범위 밖"이 아니다. **잔여 = 구현 트랙뿐**(gateway.db v2 마이그레이션[`floorplan` JSON·`device_placement`]·`PUT /api/floorplan` JSON 핸들러+스키마 검증·삭제 가드·오서링 UI·`icon` 배선+SVG 자산[✅]·템플릿 `plan.json` 제작).
*   **M10 리포트(`/admin/reports`) = 범위 제거(2026-06-24)**: 백킹 서비스인 job-proxy(D13)가 **현재 작업 예정 없음**이라 화면을 원장에서 제거한다. D13 백엔드 설계 자체는 "설계 유지·운영 차기"로 별도 존속(DESIGN.md:746·748·`svc-ext-tools.md §10.4`). job-proxy가 로드맵에 오르면 그때 `/admin/reports` 화면을 신설·설계한다. **이로써 `/admin/*`는 M2~M9 전부 설계 ✅로 닫히고, 프론트 미설계(⬜) 항목 0.**

### 10) `/admin/*` 화면 사양 (항목 2 — ✅ 2026-06-20 확정, M2~M9 전건)

**공통 admin 화면 패턴 (✅ 확정)**:
*   **레이아웃**: `관리▾` 드롭다운 진입, **전폭 콘텐츠 페이지 + 솔리드 고대비·고밀도 표면**(§11-8). admin 전용 사이드바 없음.
*   **표준 해부**: `PageHeader`(제목 + 1차 액션 버튼) + `DataTable`(열 + 행별 액션) + 표준 빈 상태/로딩 스켈레톤/에러 배너.
*   **① 생성·편집 = 모달 다이얼로그**(작은 폼). 단 **extensions(env 다수·검증)는 전폭 상세 패널 예외**.
*   **② 변경 후 피드백 = 성공 시 재조회(refetch) / WS 구동**. admin CRUD는 저빈도·정확성 우선이라 권위적 재조회. extensions는 WS `extensions_changed`가 구동(수동 refetch 불요). 홈 §8 ICD 낙관/롤백 머신은 기기 *제어* 전용 — admin CRUD 미적용.
*   **③ 파괴적·critical 액션**: 확인 다이얼로그 → 호출 → 백엔드 `403 critical-required` 시 **전역 인터셉터(§11-6, ✅ 구현 2026-06-29)**가 승격 모달·원요청 재개. 각 화면은 호출만(SDK `fetchWithStepUp` 이 자동 승격). critical 지점=M3 공간삭제·M4 기기삭제/게스트PIN·M9 remove·**M9 수동 카탈로그 add**(allowlist 부재 잔여 방어, 2026-06-29). (M4 커미셔닝은 2026-06-22 resident 하향 — critical 아님, auth.md §2.5.)

**A층 화면별 사양**(계약 확정·코드 구현됨):

**✅ M2 household (`/admin/household`) — singleton-config 화면** (2026-06-20 확정 · **프론트 구현 완료 2026-06-29**). 컬렉션이 아니라 **인라인 설정 폼 페이지**(표·모달 없음). household 모델은 **bootstrap(M1 setup)이 초기 설정**하고 본 화면에서 **수정**한다. **구현**: `routes/HouseholdAdmin.tsx` — GET prefill(빈 세대=tz·locale 기본값 표시) · partial save 허용(setup all-required 게이트 미복사) · lat/lon=refetch state 바인딩(PUT 미echo·부재 시 "—") · 저장 후 refetch(②) · `관리▾`→AdminHome 인덱스 링크. tsc·vite build 통과(라이브 E2E는 dev 시드 자격 부재로 이연).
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

**✅ M3+M4 통합 — 공간·기기 단일 오서링 화면 (`/admin/spaces`, 3-모드, 2026-06-29 확정).** 공간 CRUD(M3)와 기기 배정·평면도 핀(M3 placement·M4)이 "기기의 위치"를 같은 대상에 거는 강결합이라 **한 화면에서 운영**한다. 단 **데이터/op·API는 분리 보존**(통합은 *화면 레벨*; spaces·floorplan·placement·assign 엔드포인트는 그대로 — 백엔드 추가 0). **3-모드**(홈 DevicePane `[그리드|평면도]` 토글 패턴 재사용, 서브패스 deep-link):

| 모드 | 라우트 | 내용 | 비고 |
|---|---|---|---|
| **기기 배치**(기본·우선) | `/admin/spaces` | 기존 도면 backdrop(geometry 잠금) + 기기 핀 드래그(`PUT .../placement`) + 방-드롭 자동 공간배정 + 핀 인스펙터(라벨 수정) + 미등록 기기 등록 | `FloorplanView` 재사용 + drag. **✅ 구현·브라우저 검증 2026-06-29**(드래그=CTM px→m·방-드롭 auto-assign·핀 인스펙터 라벨 수정[partial-update]·**통합 미배치 트레이**[미배치/미등록 구분 없음 — 라벨 없으면 product_name 기본, 배치 시 자동 등록]·핀 제거·`onFloorplan` 재fetch) |
| **목록** | `/admin/spaces/list` | 공간 list CRUD(M3) + 기기 배정/라벨/공간변경/삭제(M4) | **평면도 불요 폴백**. **✅ 구현 2026-06-29**(공간 추가/이름[inline]/삭제[cascade 확인+critical 승격]·기기 라벨[inline]/공간[dropdown]/삭제[critical 승격]·미할당 배정[이름+공간]·공유 토스트) |
| **평면도 편집**(드묾·디엠퍼사이즈) | `/admin/spaces/structure` | 방 추가/이름변경/삭제 + 리사이즈(폼-구동 A안) + 공간 CRUD(방=공간) | **✅ 구현 2026-06-29**(`FloorplanEditor` 공유 컴포넌트 + `floorplanOps` 순수 ops[setup과 공유] + per-op 영속: 추가=`POST space`+`PUT floorplan`·이름=`PUT space`·삭제=`DELETE space` G1 409·리사이즈=`PUT floorplan` 디바운스 + hydration `space_id→이름`) |

- **탭 순서·기본값(2026-06-29 확정)**: 빈도·우선순위순 `[기기 배치 | 목록 | 평면도 편집]`, **기본=기기 배치**(base `/admin/spaces`). 근거: 평면도는 보통 setup에서 생성되므로 평시 존재 → 기기 배치(주 작업)가 바로 동작. **평면도 편집은 setup-time·드묾이라 마지막·디엠퍼사이즈**(흐린 탭). 평면도 없는 예외 세대는 기기 배치 빈 상태가 dead-end가 아니라 **"평면도 작성하기 →" CTA**(→평면도 편집)로 안내(목록은 평면도 불요라 별도 진입 가능).
- **분리 원칙(load-bearing)**: ① **API/데이터는 분리**(`handlePlacement`는 `space_id` 불변=시각 오버레이; assign은 별도 partial-update). 단 **기기 배치 모드 UX는 연결**(2026-06-29): 핀을 방 안에 드롭하면 그 방의 `space_id`로 **자동 배정**(placement PUT + assign PUT 2콜, "○○으로 배정됨" 피드백; 방 밖이면 공간 유지) — M3+M4 "드래그=배치+배정" 실현, 어긋남 자체를 차단(구 "재배정 제안"을 자동연결로 대체). ② partial-update(라벨·공간 독립)·평면도-less 폴백 보존. ③ **제어가능성=label+space(M4)지 placement 아님** — 미배치 기기도 정상 제어. ④ **역방향 seam — 배정 시 centroid 자동배치(2026-06-30, 모바일 옵션 A · ✅ Gateway 구현)**: 공간 배정(`PUT …/{ep}` `space_id`) 시 placement가 없고 그 공간에 평면도 방이 존재하면 **Gateway가 centroid placement를 자동 생성**(서버측 — 평면도 비렌더 클라(모바일)도 배정만으로 월패드/웹 평면도에 핀 등장). ①(핀 드롭→공간 자동배정, 클라 UX)의 역방향(공간 배정→핀 자동배치, 서버 seam). 다수 기기 겹침=시작 위치(넓은 화면 nudge). **기존 placement는 보존**(덮어쓰기 금지). 구현=`services/gateway/placement_centroid.go`(`autoPlaceAtCentroid`·`roomCentroidForSpace` 바운딩박스 중심) + `floorplan_changed`(placement) 발행, 테스트 `placement_centroid_test.go`(centroid·보존·방없음·라벨전용 4케이스 + 풀 스위트 green).
- **기기 편집 = 공유 인스펙터**: 라벨 수정·삭제(critical)·공간 재배정은 **목록 행/핀 양쪽에서 같은 인스펙터**로 접근(단일 write 경로=partial-update, UI 중복 0). 목록=라벨 인라인 1급, 기기 배치=핀 선택 시 인스펙터 2급(주 도구는 x/y 드래그). 인스펙터는 `@omnihub/ui` 공유 후보(홈 DeviceCard와 로직 겹침).
- **`/admin/devices`(구 M4 단독 라우트)는 폐지·흡수**(greenfield). M4 기기 배정·삭제 기능은 본 화면 *목록 모드* + *기기 배치 모드*로 재귀속. nav `관리▾`는 단일 항목 "공간·기기".
- 아래 M3/M4 상세 사양은 각각 **구조/목록 모드의 내용물**로 존속(2026-06-20 확정 detail 유효).

**✅ M3 spaces (`/admin/spaces` 목록·구조 모드) — 컬렉션 화면**(list+모달 기준 케이스, 2026-06-20 확정).
*   **Read** `GET /api/spaces`→`[{id,name}]`(resident). **표 열**: `이름` · **`기기 수`**(파생 — `GET /api/devices` assigned 중 `space_id` 매칭 카운트) · 행 액션 `편집`·`삭제`.
*   **생성** "+ 공간 추가" 모달 — 입력 **`name`만**. **`id`는 백엔드가 생성**(불투명 `space-<uuid>`, 자동화·기기가 `space_id` 참조하므로 이름 변경에도 안정). `POST /api/spaces` (요청 바디 `{name}`) → `{id}` 반환(resident). ✅ **구현 완료(2026-06-22, 갭B)**: 바디 `{name}`만 수용·서버 uuid 생성·클라 id 무시·append-only(중복 이름 허용). 정본 DESIGN §26.
*   **편집** 모달, `name`만(`PUT /api/spaces/{id}`{name}, `id` 불변, resident).
*   **삭제(critical) — G1 가드(§13-6, 2026-06-29 정정)**: 배정 기기가 있으면 `DeleteSpaceTx`가 **`409 ErrSpaceHasDevices`로 거부**한다(구 "기기 미할당 cascade" 폐기 — 평면도 placement·정합 보호). UX: 기기 N개 배정 시 **"먼저 재배정" 선차단**(API 미호출), 0개면 확인 → `DELETE /api/spaces/{id}` → `403 critical-required` → 전역 인터셉터(§11-1, ✅ 구현) 승격·재개.
*   **검증** `name` 필수. **동시성** `event:home:profile_updated` 발행·WS §3 미포함 → refetch(②).
*   **bootstrap 초기 등록(2026-06-20 확정)**: 공간 초기 등록은 **household와 동격으로 first-run setup 마법사(M1)에 포함**한다(`POST /api/spaces`, DESIGN.md D19 setup 흐름). 즉 household·공간 모두 **bootstrap이 초기 구성**하고 이후 `/admin/household`·`/admin/spaces`에서 **수정**하는 동일 패턴. setup 마법사 화면 흐름은 §11-12에서 설계.

**✅ M4 devices (`/devices` — resident 가시, 2026-06-30 `/admin/spaces`에서 분리) — 2-섹션 컬렉션**(2026-06-20 확정 · 통합 2026-06-29 · 분리 2026-06-30). **커미셔닝(기기 추가)은 모바일 앱 전담(§12-3)**, 웹 `/devices`는 **할당·편집·삭제만**(배정·라벨=resident, 삭제=critical 승급). **거주자 누구나 메뉴 노출**(구 admin:* 게이트 해제 — 기기 배정/배치는 resident scope이므로, §11-7 분리 노트). 미할당은 WS(`unassigned_changed` U9·`commissioning_result` U10)로 등장. 모델(proto): 노드=`NodeInfo`(vendor/product)+복수 `NodeEndpoint`(ep별 `device_type`+`clusters`).
*   **① 미할당 섹션(per-node)**: 행=노드(NodeInfo + ep별 canon ko 타입·역할 미리보기 §5). `[할당]` 모달 = 노드의 **할당 가능 ep 열거**, 각 ep `label`+`space` 입력 → ep별 `PUT /api/devices/{node_id}/{ep}`(device_type 서버 스냅샷). 단일 ep 축약, **infra(RootNode/Aggregator) ep 제외**(§5). resident.
*   **② 할당됨 섹션(per-endpoint, node로 그룹)**: NodeInfo 헤더 + ep 행(다엔드포인트 가독성, 단일 ep=단일 행). 열 `label`·`타입`(canon ko §5)·**`역할` 배지**(target/controller/sensor 파생; infra 미표시)·`공간`·`[편집][삭제]`. **편집 모달** `label`+`space` 재-PUT(resident). **partial 분리(2026-06-29)**: 라우트가 부분 갱신을 지원하므로 이름 변경(`{label}`)·공간 이동(`{space_id}`)을 **독립 액션**으로 분해 가능(둘 다 단일 모달로 묶지 않아도 됨). 미할당 온보딩은 둘 다 보내고, 라벨만 부여하면 공간 미지정이라도 제어 가능(svc-gateway 라우트 표).
*   **③ 삭제(critical, per-NODE)**: ⚠️ 할당/편집은 ep 단위지만 삭제는 **node 전체** — `DELETE /api/devices/{node_id}`→`MatterService.RemoveNode`(물리 기기 패브릭 영구 제거, 전 ep 소멸). 확인 다이얼로그 "**기기 전체(모든 엔드포인트) Matter 패브릭 영구 제거 — 복구 불가**" → `403 critical-required` → 인터셉터(§11-1) 승격·재개.
*   **동시성**: 할당/삭제 후 refetch(②) + WS `device_state`/`unassigned_changed` 보강. M3 "기기 수"가 `space_id` 참조.

**✅ M9 extensions (`/admin/extensions`) — master-detail 상세 패널**(공통패턴 ① 예외, 2026-06-20 확정 · **프론트 구현 완료 2026-06-29**, `routes/ExtensionsAdmin.tsx`). 좌 마스터 목록(상태배지·config_version) + 우 상세(정보·env_schema 구동 config 폼·라이프사이클). `WSContext.onExtensions` 구독(removed→제거). remove=critical(전역 인터셉터). **확장 추가([+]) = 수동 entry JSON 입력**(아래 ① — 프리뷰·trust 경고·`POST /api/extensions`). failed 상태=재시도/비활성화 둘 다 도달. tsc·vite build 통과.
*   **마스터 목록**: `GET /api/extensions`(resident, `sys:extensions` 1-hop) → 행: 이름·**상태 배지**(running/stopped/validated/validation_failed)·`config_version`. `[+ 확장 추가]`=수동 entry JSON 입력(아래 ① 구현, URL fetch 는 ② forward-spec).
*   **확장 추가 — 2단계 로드맵(2026-06-29 수동 입력 MVP 확정·구현)**:
    *   **① 수동 entry JSON 입력 (MVP, ✅ 구현 2026-06-29)**: 마스터 목록 `[+ 확장 추가]` → **카탈로그 entry JSON 붙여넣기** 패널(seed `*.json`의 `entry` 객체) → 클라 `JSON.parse` 1차 검증 + **프리뷰**(name·**image_url**·env_schema 키·manifest tools/events 요약) → `POST /api/extensions`(**critical**, body=entry) → `Supervisor.AddCatalogEntry` pass-through 단독 검증·`cataloged` 적재. 구조위반→400·중복명→409(insert-only, **update 경로 없음** — 재붙여넣기 편집 불가). 추가 후 env 값·enable은 기존 config/enable 흐름. ⚠️ **trust-model divergence(사용자 수용 2026-06-29)**: 수동 입력은 "검증된 카탈로그 출처 인증"을 우회 → supervisor가 **image allowlist 미강제**(이름·버전·manifest·필수env 검증은 유지). 단일세대 신뢰모델(D1 — 설치권한=사용자, `extension-lifecycle.md §31·§8.5`)상 홈오너 자기 결정으로 수용하되, **(a) critical 게이트**(allowlist 부재의 잔여 방어 — 임의 image_url=임의 코드 도입을 홈오너 elevate 로 제한, 자녀·공용 월패드 차단; 전역 인터셉터 자동 승격·프론트 비용 0, remove 와 대칭) + **(b) 추가 패널에 "검증되지 않은 이미지 실행 가능" 경고** 표시(2중 방어, 보안 리뷰 2026-06-29).
    *   **② 외부 카탈로그 URL fetch·분석 (forward-spec)**: 외부 사이트와 직접 API 결합이 아니라 **확장서비스용 카탈로그 URL**을 입력 → OmniHub가 fetch·JSON 분석 → 프리뷰 → `AddCatalogEntry`(decouple). 보안=이미지 allowlist(§6)+Supervisor 정적검증, **벤더 서명 생략**(D1·Greenfield). 카탈로그 파일 규격·URL fetch·출처 인증(§9)=forward-spec(외부 카탈로그 제공 로드맵 시 ①에 가산).
*   **상세 — 정보**: `GET /api/extensions/{name}` → description + **권한 매니페스트 비-게이팅 표시**(tools/context/events, 정보성·consent 없음). **✅ 백엔드 노출(B1, 2026-06-29)**: manifest 는 store 영속분(`Extension.Manifest`)이나 `catalogMap`(sys:extensions·WS 스냅샷 공용)은 의도적 제외 → **`GetConfig` 응답에만 `manifest_json`(string passthrough) 추가**(`supervisor.proto`·`server.go`·`extGetConfig`). sys:extensions·WS push 무변경(스냅샷 비대화 회피). 빈 문자열=미설정→필드 생략. enable 화면 비-게이팅 표시(`extension-lifecycle §4·§6`) 데이터 출처 확정.
*   **상세 — config 폼**: **`env_schema` 스키마 구동**(키·표시명·설명·필수). 전체 셋·빈값=미적용·**마스킹 없음**(secret 플래그 부재). `PUT /{name}/config` → `validated`/`validation_failed`+`validation_msg`+`config_version`++. resident.
*   **상세 — 라이프사이클**: enable/disable(resident, **enable은 `validated` 전제**). **remove=critical**: "deprovision — env·관리볼륨 영구 삭제" → `DELETE /api/extensions/{name}` → 인터셉터(§11-1) 승격·재개.
*   **상태·동시성**: desired↔actual(running/stopped)·`config_version`·`validation_msg` 표시. **WS `extensions_changed` 구동**(refetch 불요), `removed:true`→목록 제거.

**✅ M6/M7 members·온보딩 (`/admin/members`, admin:*) — 전원 프로필 관리 + 멤버십**(2026-06-20 확정, B). 프로필 데이터·계정은 **aib-auth에 위임**(자체 폼 발명 안 함).

> **🟢 구현 완료(2026-06-29, `frontend/web/src/routes/MembersAdmin.tsx`)** — SDK 경로 정렬. 로스터=`authClient.admin.getUsers()`(라이브, status∈{ACTIVE,INACTIVE,SUSPENDED} 필터·`__admin__` role 로 관리자 표기) / 프로필 편집=5레이어 폼 + 메신저 연동(키=**aib-auth `profile-definitions.json` 정본과 1:1**: `birthdate`·`preferred_temp_min/max`·`preferred_lux`(Agent `core.py` 직독)·`quiet_start/end`·`accounts{telegram,discord}`(Gateway→messenger_routing 투영) — member-profiles.md §2 도 seed 에 맞춰 정렬 2026-06-29, `notification_quiet_*`→`quiet_*` 개명·소비자 키 통일)→`PUT /api/member-profiles/{id}`(미러 write-through, 🔴 레이어5는 reveal 게이트). **신원(name·email)·위임 PIN = admin 대리관리 지원**(aib-auth **v0.16.0** /admin/users/{id}/{name,email,pin} 신설로 2026-06-29 "어디서도 불가" 이연 해소). name·email 은 top-level User 필드라 미러(`state:home:profiles` = profileData-only)·B3·Gateway 비경유 — `admin.updateUserName`·`admin.updateUserEmail` **Browser SDK 직접**(deleteUser·updateUserStatus 와 동형, /admin/* 는 service 토큰 거부). 로스터·이름 피커는 라이브(getUsers/ListMembers)라 별도 미러 동기 불요. email 은 서버가 형식·중복 검증. self/last-admin lockout 벡터 아니라 무가드. 본인도 `/profile` `updateMe` 로 변경 가능(U12). **위임 PIN 초기화**=`admin.resetUserPin`(DELETE /admin/users/{id}/pin) — PIN·잠금(fail_count/locked_until) **제거뿐**, 관리자는 값 설정 불가(본인만 `/profile setPin` — 위임 토큰의 본인 증명 모델 유지). 상태(set/locked)는 `admin.getUserPinStatus`(값 비노출) 로 표시. 분실·연속실패 잠김 복구용. 비번=`resetUserPassword`(계정 관리, 기구현) / 온보딩=`admin.createUser`(임시비번·자동 resident)**＋미러 시드 PUT**(getUsers 는 라이브라 로스터엔 즉시 보이나 Agent 미러는 PUT 전까지 공백) / 생명주기=`resetUserPassword`(본인 행 비노출)·`updateUserStatus`(본인·마지막 admin INACTIVE/SUSPENDED 비활성 — 웹 1차 lockout 가드)·멤버십 해제(`removeRole/GroupMember`)·`deleteUser`(이름-타이핑 확인+2-call: SDK→`DELETE /api/member-profiles/{id}` 204 미러 purge). ⚠️ **delete 의 클라 측 proactive elevate(§596 "버튼 활성화 전 elevate 요구")는 미적용 — 사용자 확정 이연(2026-06-29)**. 1차 구현은 이름-타이핑 확인 + self/last-admin 비활성 + 서버 409(aib-auth 마지막 `__admin__`)로 **삭제 안전 보장**은 충족. elevate 가 추가로 막는 *비대면 점유 세션 재인증*(타이핑 확인=오삭제 마찰과 위협모델 상이)은 설계가 advisory 로 명시했고 사용자가 후속으로 이연 결정. (`getUsers().roles`=role **이름**(aib-auth `GetUserRoleNamesBatch`=`roles.name`)이라 `__admin__` 카운트 가드는 정상 — 검증 완료 2026-06-29.)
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

**완료 경계(확인됨, 의도)**: `configured`는 **`spaces>0`에서 true로 뒤집힌다 = 스텝5(세대원) 이전**. 일단 공간이 생기면 `/setup`은 `/`로 리다이렉트되고 세대원은 `/admin/members`에서만 도달한다. 즉 스텝5는 **동일 세션 내 tail**로만 마법사에서 수행되며, 중단 시 후속 화면으로 조용히 이연된다(설계상 skip 가능 — 스텝4·5 `필수`=skip 가능 표기와 정합). **PIN 은 별도 마법사 스텝이 아니다(2026-06-30 확정)** — 본인만 설정 가능(대리 불가)이라 전원 `/profile` self-register, setup step6(완료 화면)은 **안내 문구로 유도**만 한다(§450).

**선형 마법사 스텝:**
| # | 스텝 | 메커니즘 | 필수 |
|---|---|---|---|
| 1 | **최초 관리자 생성** | `AuthSetupClient.bootstrap({admin:{username,email,password,name}})`(keyless — username=로그인 아이디(불변)·name=표시이름 분리 입력, v0.17.0). 거주자 role/group·S2S 클라이언트 등 seed=**SEED_FILE**(D19, 위저드 미입력) | ✅ |
| 2 | **세대 설정** | `PUT /api/household`(household_name·address·timezone·locale, address→lat/lon 서버 파생) | ✅ |
| 3 | **공간 등록** | `POST /api/spaces` (바디 `{name}`)→서버 id 반복 | 권장(≥1, skip 가능) |
| 4 | **세대원 등록** | `authClient.admin.createUser({username,email,name,password(임시),profileData})`(admin:* 세션, 메일 미발송·즉시 ACTIVE — username 필수 v0.17.0, email 미입력 시 `<username>@family.local` 가상 생성) + 거주자 role/group 멤버십 할당. 관리자 본인=이미 거주자 | skip 가능(M7서 추가) |
| 5 | **본인 보안(권장)** | `setPin({currentPassword,newPin})`(월패드 chat·§9-A 해제 전제) + `passkeyRegisterInitiate/Verify`(강인증) | skip 가능(/profile U12) |
| 6 | **완료** | → `/`(홈) 전환 | — |

*   **스텝4 방식(확정)**: 관리자가 세대원 계정을 **직접 생성**(admin.createUser, 임시 비번)하고, 세대원은 이후 `/profile`(U12)에서 본인 비밀번호·PIN·Passkey를 설정. 단일세대=가족 물리 동석이라 임시 비번 핸드오프 현실적, 메일 인프라 불요. **M7 런타임 온보딩도 동일 메커니즘**(admin.createUser + 멤버십).
*   **필수/skip**: 1·2 필수, 3 권장(≥1 공간), 4·5 skip 가능(나중에 `/admin/members`·`/profile`). 5(본인 PIN·Passkey)는 월패드 chat·강인증 전제라 **권장 프롬프트**.
*   **재진입 멱등 계약 (2026-06-22 확정 — 뒤로·재개 중복/덮어쓰기 차단)**: 각 스텝은 진입 시(신규/재개/뒤로 무관) **서버 상태를 먼저 GET**하고, 쓰기는 **현재 서버 목록 대비 낱개 diff**로 한다 — **"다음" 시 전체 재제출(맹목 재-POST) 금지**. 근거: `POST /api/spaces`·`admin.createUser`는 **append-only**(spaces=`db.go:253` INSERT, ON CONFLICT 없음 → 서버-id 전환 시 재호출=중복 공간; createUser=중복 username/email 에러).
    | 스텝 | 진입 시 GET | 쓰기 단위 | 재진입 시 |
    |---|---|---|---|
    | 3 세대(household) | `GET /api/household`(GAP A) → 폼 prefill | `PUT`(upsert·전체 치환) | prefill로 기존값 표시, 빈 폼 덮어쓰기 방지 |
    | 4 공간(spaces) | `GET /api/spaces` → 칩/리스트 렌더 | 추가=`POST {name}`·삭제=`DELETE /{id}`(낱개) | 이미 만든 공간 표시, 추가분만 POST |
    | 5 세대원(members) | `GET /api/member-profiles`(admin:*) → 리스트 | 추가=`admin.createUser`(신규 아이디만) | 이미 등록자 표시, 신규만 createUser |
    이는 §11-12 진입 가드 "GET-우선" 전제의 구체 계약이며, GAP A(`GET /api/household`)·GAP B(`POST /api/spaces` 서버-id)가 이 계약의 **선결 조건**이다. (평시 M2·M3·M6 admin 화면은 본래 GET→리스트→낱개 쓰기 구조라 동일 계약을 이미 충족 — 마법사가 같은 패턴을 재사용하면 된다.)
*   **마법사 ↔ 운영 화면 = 공유-분기 경계 (2026-06-22 확정 — 별개 UI, 특례 없음)**: 부트스트랩 화면(`/setup` 스텝)과 운영 화면(`/admin/spaces`·`/admin/members`)은 **별개 UI**다 — 같은 기능을 쓰더라도 과업 프레이밍이 다르다(마법사=선형·가이드·추가 위주 / 운영=임의접근·full CRUD·파괴적 포함). **공유되는 것은 UI가 아니라 그 아래 계층**: API·데이터 계약·검증·reconcile 계약·폼 프리미티브(`@omnihub/ui` R1 *로직 공유/인스턴스 앱 소유*, §11-11). 셸·노출 조작 집합·톤·크롬은 분기한다.
    *   **파괴적 조작 = 운영 인터셉터 재사용, 백엔드 특례 0**: 공간 삭제(critical)는 마법사에서도 **기존 전역 critical 승격 인터셉터(§11-6 항목 "전역 critical 승격 인터셉터")를 그대로 재사용**한다. **웹 critical 승격 = PASSWORD/MFA**(§2 2단계, frontend.md 위 단말별 표)이고 사용자는 **스텝1에서 비밀번호를 이미 생성**했으므로, 스텝4 오타 공간 삭제 → `403 critical-required` → 비밀번호 모달 → 자동 재개가 막힘없이 동작한다. ⚠️ **부트스트랩 critical 면제 같은 백엔드 특례를 두지 않는다**(critical 우회 경로 신설 = 보안 악취 + `configured` 신호는 스텝4 첫 공간 추가 시 true로 뒤집혀 "부트스트랩 중" 판정식으로 신뢰 불가).
    *   **세대원(스텝5)은 승격 불요**: 세대원 CRUD(생성·편집·제거)는 critical이 아니라 **`admin:*`**(critical 목록=게스트 PIN·DELETE 기기/공간·확장 remove에 미포함; 커미셔닝은 2026-06-22 resident 하향, `auth.md §2.5`). 부트스트랩 관리자=`__admin__`→`admin:*` 보유라 **기존 세션으로 전부 동작**(승격 모달 자체 불요). 잔여 관심사는 중복 email 방지(위 reconcile 계약)뿐.
    *   ⚠️ **월패드 부트스트랩 잔주(post-MVP)**: 공용 월패드는 critical 미지원(§2 2단계)이라 월패드에서 `/setup`을 돌리면 공간 삭제 승격이 불가하다. 정본 `/setup`은 웹이고 월패드 프론트는 최하위 우선순위이므로, 월패드 셋업은 **추가 전용 + 정정은 웹에서**로 둔다(post-MVP).
*   **스텝3 post-MVP 확장 — 평면도 템플릿/작도 2경로(§13-7)**: 평면도 기능 ship 시 스텝3이 **① 템플릿 선택**(벽·방 폴리곤 geometry+기본 이름 일괄 구성, 이름·영역 수정) **② 직접 작도**(방·벽 그리기 편집기) **③ 이름만(현행 MVP)**로 확장. (JSON 전용 개정으로 "자기 이미지 업로드" 경로 폐기 — §13-1.) 템플릿=프론트 정적 자산, 백엔드 무변경(`POST /api/spaces` + `PUT /api/floorplan` geometry JSON 재사용). MVP는 ③(이름만)으로 동결 유지.

## 12. 개인 모바일 앱 클라이언트 (3종 #3 — Capacitor, 2026-06-18 확정)

개인 스마트폰용 **Capacitor 래핑 앱**. **비밀번호 로그인 개인 단말**로(2026-06-30 단순화 — 아래 §12-1) critical 승급은 비밀번호 재입력으로 가능하고, 재실 presence·Matter 커미셔닝 네트워크 설정 등 **단말 하드웨어 의존 임무를 전담**하는 동시에 **제어·Agent Chat 표면**을 갖춘다(셸 레이아웃 §12-5, 공유 `@omnihub/ui` 소비). **프로필·계정 관리는 웹 전용** — 모바일은 `제어 · 대화` 2탭 + 슬림 `설정`(presence·로그아웃)만. 별도 코드베이스(§1).

> **구현 순서(2026-06-29 확정):** 현재 `frontend/mobile` 스캐폴드는 **plain Vite React-DOM(웹/PWA)**으로 착수했고, **Capacitor 네이티브 래핑 + 단말 하드웨어 의존 임무(§12-3 Matter 커미셔닝·§12-2 백그라운드 presence wake)는 후속 네이티브 트랙(post-MVP)**으로 이연한다. 즉 일반 앱 표면(제어·chat)을 웹 스택으로 먼저 세우고, 네이티브 의존부는 Capacitor 단계에서 합류. 본 §12 설계(최종 형상=Capacitor 네이티브)는 그대로 정본이며, 차이는 *구현 시점*뿐이다(커미셔닝은 그 사이 대시보드 미할당 배지·`commissioning_result` 토스트로만 노출, 개시 경로는 네이티브 합류 시 활성).

### 1) 인증·승격 (2026-06-30 단순화 — 비밀번호 로그인만)
*   **로그인 = aib-auth Browser SDK 비밀번호 로그인만**. Passkey/생체·MFA 로그인 **미지원**(폰은 비밀번호 단일 경로 — 단순성). MFA·Passkey **설정 자체가 모바일에 없음**(계정·보안 surface 웹 전용, 아래).
*   **critical 승급 = 비밀번호 재입력**: `/auth/token/elevate`(**PASSWORD**) → 5분 `omnihub:critical`. 웹 step-up 인터셉터(§11-3)와 동형 — critical op(기기 삭제·게스트 PIN 등)에서 `403 critical-required` → **비밀번호 모달** → elevate → 원요청 재개. 생체/Passkey 승급 미사용. (PIN 승격 불가 — v0.11.0.)
*   **프로필·계정·민감정보 surface 없음(2026-06-30)**: 본인 프로필 편집·메신저 ID·계정보안(비번 변경·MFA·Passkey·**PIN setPin**)·세대원 관리(admin caregiver)·온보딩은 **전부 웹 전용**으로 이전. 모바일은 제어·대화 + 슬림 설정(presence·로그아웃)만(§12-5). → 모바일이 민감정보를 렌더하지 않으므로 **§9-B 마스킹 정책 적용 대상 없음**(공용 월패드 §9-A와 동형 N/A). ⚠️ §9-B·§306 모바일 귀속은 후속 정합 대상.

### 2) 재실 presence (D23-2 G2 — ✅ 옵션 1 확정 2026-06-21)
*   ✅ **재실 판정 = 옵션 1(앱 BSSID 자가보고 + TTL)**(G2 2026-06-21 확정, 정본 `svc-gateway.md` 재실 §·근거 `design/presence.md`). 앱이 **현재 접속 AP의 BSSID가 등록 홈 BSSID 집합에 속하는 동안 주기 하트비트**(`/api/presence/heartbeat`, `X-Presence-Token`) + 외출=하트비트 침묵 TTL(기본 30분) 추론, 지오펜스는 iOS wake 보조(~100m). 옵션 2(서버 스캐너)는 seam 덕에 무비용 후속 업그레이드로 보류 — 채택 시에만 앱 역할이 IP-브릿지 바인딩으로 전환(presence.md §7.3).
*   **앱이 하는 일(옵션 1 등뼈)**: ① **BSSID 읽기** — iOS `NEHotspotNetwork.fetchCurrent`(14+)·Android `WifiInfo.getBSSID()`(둘 다 Location 권한) ② **로컬 멤버십 매칭** — 현재 BSSID ∈ 홈 집합일 때만 하트비트(본문 `{present}`만, BSSID는 서버로 안 보냄) ③ **하트비트 펌프** — iOS region monitoring wake로 BSSID 확인 촉발 / Android foreground service·WorkManager ④ 등록 시 Gateway 발급 **장수명 기기 presence 토큰**으로 백그라운드 무재로그인 보고.
*   **앱이 안 하는 일**: 자기 WiFi MAC 보고(iOS/Android 모두 읽기 불가)·"고정 Wi-Fi 주소" 안내 — 둘 다 옵션 2(스캐너 MAC 추적) 관심사라 옵션 1엔 불요.
*   **홈 BSSID 집합 조립 = A(SSID-그룹 기회적 확장, 2026-06-21 확정)**: 앱은 한 번에 접속 AP 하나의 BSSID만 보므로 메시/다중 AP 세대에서 집합이 불완전 → false-away 위험. 조립 규칙: **등록 시 현재 BSSID + 그 SSID 저장 → 이후 presence ON·앱 포그라운드에서 같은 등록 SSID의 새 BSSID 관측 시 자동으로 집합에 추가**(SSID는 보안 식별자 아닌 **그룹핑 힌트**로만). 확장분은 authed 포그라운드 경로로 Gateway `presence_devices.home_bssids`에 upsert 동기(재설치 복구). **공유기 교체(SSID 변경)=재등록 프롬프트**. 자기유지·메시 커버·추가 UX 거의 0.
*   **권한·등록 흐름 상태머신 (2026-06-21 확정, 슬림 설정 ⚙ — 2026-06-30 프로필 탭 제거로 이동)**:
    ```
    [OFF] "재실 자동 감지" 토글 OFF (★기본 — 프라이버시)
      │ 사용자 ON →[EXPLAIN] 왜 필요한지 안내(재실 자동화·백그라운드 위치)
      →[PERMISSION] 위치 권한(foreground→background/Always; iOS 2단계·Android 백그라운드+foreground service) — BSSID 조회+iOS wake에 필수
         거부→[DEGRADED]
      →[REGISTER] POST /api/presence/device/register(인증, 홈 WiFi·현재 BSSID 동봉)→presence 토큰(X-Presence-Token) 발급·네이티브 저장
      →[ACTIVE] 네이티브 백그라운드 하트비트(§12-2·§12-6) — 설정(⚙)에 재실/외출·last-seen 표시
         토글 OFF / 권한 회수 →[OFF]/[DEGRADED]
    ```
    *   **A. 기본 OFF·명시적 opt-in(확정)**: 백그라운드 위치=프라이버시 민감 → **기본 비활성**, 설정(⚙)에서 켤 때만. presence는 보조 자동화라 꺼도 시스템 동작.
    *   **B. 권한 거부/회수 → DEGRADED(확정)**: "재실 자동 감지 비활성 — 위치 권한 필요" + 재요청 CTA. 강제 안 함.
    *   **C. 권한 셋 확정(옵션 1)**: 백그라운드 **Location 권한**(iOS wake 보조 + BSSID 조회 — 양 플랫폼 공통). iOS=Always(region monitoring wake) 2단계 요청 / Android=백그라운드 위치 + foreground service. (옵션 2 업그레이드 시 앱 권한은 오히려 축소 — 스캐너가 등뼈.)

### 3) Matter 커미셔닝 네트워크 설정
*   앱이 **신규 Matter 기기의 네트워크 설정(WiFi 자격 전달 등)을 단말에서 수행**한 뒤, Gateway를 통해 Matter 커미셔닝을 요청한다(2026-06-18 확정). 커미셔닝 결과는 WebSocket `commissioning_result`로 수신(§10-B).
*   네이티브 Matter SDK 연동은 Capacitor 플러그인 경로(`DESIGN.md` 프론트엔드 스택).
*   **커미셔닝 UI 상태머신 (2026-06-21 확정, 제어 탭 `[+ 기기 추가]`, ⚠️ 2026-06-30 critical 단계 제거 정정)**:
    ```
    [IDLE]→[NATIVE_PROVISION] OS 커미셔닝 시트(BLE 탐색·QR 스캔·Wi-Fi/Thread 자격, 플랫폼 UI 주도)
         실패/취소→에러 / 성공→플랫폼이 credential 을 앱에 전달
                              (iOS = onboardingPayload 문자열 / Android = passcode+ip+port)
      →[BACKEND_COMMISSION] POST /api/devices/commission → 202 {commission_id}
                              body = iOS {pairing_code} | Android {passcode,ip,port}
                              → matter.js IP 세컨드어드민 (409 = 다른 커미셔닝 진행 중)
      →[WAITING] 결과 대기(matter.js 60s 타임아웃 DM2) — ★202는 성공이 아님
         · 웹·월패드: WS commissioning_result (commission_id 매칭)
         · 모바일    : GET /api/devices/commission/{id} 폴링(2~3s, 상한 90s)
         ├[SUCCESS] status:"ready" → 토스트+기기목록 refetch → ★즉시 배정 프롬프트
         └[FAILURE] status:"failed" → 에러+재시도 (TIMEOUT/DELIVERY_FAILED)
    ```
    *   **⚠️ critical 승급 단계 제거(2026-06-30 정정)**: 구 상태머신(2026-06-21)은 `[ELEVATE] Passkey→critical`로 시작했으나, **2026-06-22 커미셔닝 critical→`omnihub:resident` 하향**(DESIGN.md G1·§384, auth.md §2.5, 본 §12-6 흐름1)을 반영하지 못한 stale 잔존이었다. 커미셔닝은 거주자 baseline로 수행되므로 별도 승급 없이 `[IDLE]→[NATIVE_PROVISION]`으로 직행한다. (critical 유지 op(DELETE 기기·게스트 PIN 등)는 **비밀번호 재입력 승급** — §12-1.)
    *   **두 페이즈·두 실패원 분리**: 네이티브 프로비저닝(BLE/네트워크 — OS 시트 처리·표시) vs 백엔드 커미셔닝(matter.js IP — "OmniHub 등록 중…" 60s). 사용자 표시=`스캔→프로비저닝(OS)→등록 중→완료`.
    *   **A. 성공 직후 즉시 배정 프롬프트(확정)**: 커미셔닝된 기기는 미할당 → **바로 label+space 배정 폼**(M4 `PUT /api/devices/{node}/{ep}`, 모바일이 방금 추가했으니 자연). skip 시 미할당 잔존(나중 배정).
    *   **★ 모바일은 "배치(placement)"가 아니라 "배정(assignment)"만 한다 — 평면도 제외 유지(2026-06-30 확정, 옵션 A).** 커미셔닝 후 사용자가 원하는 "기기 배치"는 **공간 배정으로 충족**한다(제어·조직화의 본질=label+space, placement는 순수 시각 enhancement — §594 ③). 폰은 평면도를 렌더하지 않으며(§12-5·§13 제외 불변), 평면도 오서링은 admin/web 전용이라 **커미셔닝 시점에 평면도가 없는 경우가 흔하다**(그럼 어차피 배정 폴백). **배정 시 핀 centroid 자동배치(seam)**: 기기를 공간에 배정할 때 그 공간에 평면도 방이 존재하고 placement가 없으면 **방 중심(centroid)에 핀을 자동 생성** → 모바일이 평면도를 만지지 않고도 기기가 **월패드/웹 평면도에 "놓인 채" 등장**(평면도의 소비자=월패드 풀캔버스·웹 개요지 폰이 아님). 정밀 위치 조정은 넓은 화면(월패드/웹)에서. 한 방 다수 기기는 centroid에 겹쳐 쌓임(시작 위치 — 넓은 화면에서 nudge). 자동배치 위치 = **서버측(Gateway) seam**이 정본(모바일은 평면도·centroid 비계산 — 배정 PUT만). **옵션 B(폰 단일기기 포커스 핀 배치)·C(폰 전체 평면도) 기각**(폰 "너무 작게" 근거 보존, §12-5).
    *   **B. 재시도 = 백엔드부터(확정)**: 60s `TIMEOUT`/`DELIVERY_FAILED` → **pairing code 유효 시 `BACKEND_COMMISSION`부터 재시도**, 만료 시 `NATIVE_PROVISION`부터 재스캔. 네이티브 실패(BLE/네트워크)는 OS 시트 자체 재시도.

### 4) 알림 전달 — 네이티브 푸시 미도입 (2026-06-18 확정)
*   **FCM/APNs 네이티브 푸시는 도입하지 않는다.** 근거:
    *   **메신저(Telegram/Discord)가 무료·무운영·NAT-무관 릴레이**다(N6 fabric). 외출 중 critical/normal 알림은 메신저 봇으로 직접 전달되므로 별도 푸시 인프라가 불요하다.
    *   **원격 접근(remote control)을 거주자가 집안에서 열어두지 않으면 푸시를 받아도 조치할 수단이 없다** — 푸시 단독 가치가 낮다. 원격 터널링은 별도 운영 서버를 요구하므로 greenfield 단순성에 반한다.
    *   네이티브 푸시는 푸시 토큰 등록·갱신·만료 관리와 플랫폼별 페이로드 분기 등 **상시 운영 부담**을 추가하나, 메신저 릴레이로 동일 도달성을 무비용·무운영으로 확보한다.
*   **앱 내(in-app) 알림**은 WebSocket 토스트(N6 웹 소비자와 동형)로 처리한다 — 앱이 포그라운드/연결 상태일 때 한정. off-network·백그라운드 도달은 메신저가 정본 채널이다.
*   **재논의 트리거**: 메신저 미사용 사용자 비중이 높아지거나 원격 접근을 정식 도입하면 그때 푸시를 재검토한다(현재는 미도입으로 동결).

### 5) 셸 레이아웃 — 하단 탭 바 (제어·대화 + 슬림 설정, 2026-06-21 확정 · 2026-06-30 프로필 제거)
협소 세로 화면 + Capacitor 네이티브이므로 웹 2-pane·월패드 풀캔버스가 아닌 **네이티브 표준 하단 탭 바**를 쓴다. **2탭(제어·대화) + 슬림 설정(⚙) — 기본(홈)=제어**:

*   **① 제어(홈, 기본 탭)**: 공간별 매터 기기 **리스트/그리드**(세로 스크롤), 역할별 렌더(§5), §8 ICD 위젯 공유. **평면도 미적용** — 폰 협소화면은 "너무 작게" 재발하므로 **그리드만**(평면도 1차 타깃=월패드 풀캔버스 §2, 웹=개요 보조 §13; 모바일 제외). `[+ 기기 추가]` = Matter 커미셔닝 개시(§12-3, 모바일 전담).
*   **② 대화 (Agent Chat — A 추가)**: **풀스크린** chat. **개인 OAuth 세션 신원 그대로 — PIN 위임 불요**(주머니 속 개인비서; 월패드 PIN 위임·웹 2-pane 스파인과 달리 모바일은 메신저앱식 풀스크린). 공유 chat 프리미티브(§11-11 `@omnihub/ui`/chat), WS 프로토콜(§3)·인라인 액션 카드(§8 위젯·§2-1 제안) 동일. OTT 발급도 본인 세션 JWT 직접(autoGrant·PIN 경유 없음).
*   **⚙ 설정 (슬림, 2026-06-30 — 구 ③ 프로필 탭 대체)**: **presence(재실) 토글·권한·상태(§12-2) + 로그아웃**만. 프로필 편집·계정보안(비번/MFA/Passkey/PIN)·세대원 관리·온보딩 **없음 → 웹 전용**(§12-1). presence는 폰-기기 바인딩이라 웹으로 못 옮기므로(BSSID·백그라운드 wake) **모바일에 남는 유일한 설정 surface**다. (하단 탭 2개 + 헤더 ⚙ 또는 슬림 탭 어느 쪽이든 — 콘텐츠가 presence·로그아웃 2개뿐이라 경량.) **PIN setPin은 웹에서**(월패드·모바일 둘 다 PIN 설정 화면 없음 → 웹이 유일 PIN 등록 경로).

*   **chat 표면 3종 정리**: 웹=2-pane 한쪽 스파인(§11-6) · 월패드=헤더 호출 드로어(PIN, §2) · **모바일=풀스크린 탭(개인 세션)**. 셸·신원 배선은 앱 전용, chat 프리미티브·WS 클라이언트는 공유(§11-11).

### 6) 네이티브-웹 브리지 아키텍처 (Capacitor, 2026-06-21 확정)
모바일은 **WebView(웹 UI §12-5) + 네이티브 플러그인 + 공통 Gateway**의 3-레이어다. **원리: 웹 UI=오케스트레이션·표시 / 네이티브=하드웨어 능력 / Gateway(REST·WS)=공통 계약**. 결과는 WS 푸시로 UI에 역동기화돼 세 레이어가 한 상태를 공유한다.

```
WebView: 웹 UI(제어·대화·슬림 설정 §12-5) ── 포그라운드 상호작용
   ↕ Capacitor 브리지 (Promise=요청응답 · Event=네이티브→JS 푸시)
네이티브 플러그인 ── Matter 커미셔닝 · presence (모바일 전용 §11-11; 생체/Passkey 미사용 — critical=비밀번호)
   ↕ (모든 레이어 동일) Gateway REST/WS
```

*   **흐름 1 — Matter 커미셔닝**(제어 탭 `[+ 기기 추가]`, 정본 `svc-matter.md §95`·DM2): ① (커미셔닝=`omnihub:resident`, **critical 승급 불요** — 2026-06-22 하향, auth.md §2.5) 웹 UI→**네이티브 Matter 플러그인**(iOS MatterSupport / Android Home Mobile SDK) 호출 ② 네이티브가 **BLE 탐색·QR 스캔·Wi-Fi/Thread 프로비저닝**(matter.js는 IP 전용 `MATTER_DISABLE_BLE`이라 못 하는 BLE 네트워크 설정을 네이티브가 담당) ③ **플랫폼이 credential 을 앱에 전달**(iOS=`onboardingPayload` 문자열 / Android=`passcode`+`ip`+`port`, **앱이 window 를 여는 게 아님** — 2026-07-28 정정, 정본 `svc-matter.md DM2 §1`)→JS 반환 ④ 웹 UI→`POST /api/devices/commission`(credential 2종 택1, 필드 존재로 분기)→`202 {commission_id}`→matter.js가 **IP 세컨드어드민 커미셔닝**(`MatterService.Commission`) ⑤ 결과=WS `commissioning_result`(§10-B, `commission_id` 매칭)→토스트·기기목록 refetch. 모바일은 WS 대신 `GET /api/devices/commission/{id}` 폴링. **역할 분리**: 네이티브=BLE/프로비저닝 · 백엔드 matter.js=IP 패브릭 컨트롤러 · 웹 UI=버튼+표시. 기존 REST 경로 그대로 재사용(월패드·웹도 동일 WS 결과 소비).
*   **흐름 2 — presence**(백그라운드 자율, 설정 ⚙이 설정 UI, §12-2·DESIGN D21-7): **WebView가 잠들어도 동작해야** 하므로 네이티브 백그라운드가 자율 수행. ① 설정(⚙): 위치 권한+기기 등록(홈 WiFi·현재 BSSID 동봉)→`POST /api/presence/device/register`(인증)→Gateway가 장수명 **presence 토큰**(`X-Presence-Token`) 발급 ② **네이티브 플러그인이 백그라운드에서** 현재 BSSID 감지→홈 BSSID 집합 로컬 매칭+지오펜스 wake→매칭 시 주기 `POST /api/presence/heartbeat`(Tyk keyless+`X-Presence-Token`, **WebView·세션 무관·재로그인 없음**) ③ Gateway 단일 writer→`state:home:presence`+`presence_updated` ④ 웹 UI(설정 ⚙)는 **상태 표시·권한 관리만**. 신원=토큰 바인딩(위치/BSSID 신원 미포함). (G2 ✅ 옵션 1 확정 — BSSID 집합 조립 A, §12-2.)
*   **경계 요약**: 포그라운드 하드웨어(커미셔닝)=웹이 Promise로 플러그인 호출→결과 JS+WS / 백그라운드 자율(presence)=네이티브가 자기 토큰으로 독립→웹은 설정·표시 / 모든 레이어가 동일 Gateway REST·WS에 붙어 **WS 푸시로 UI·네이티브가 한 상태 공유**. 제어·chat·설정 UI=공유 `@omnihub/ui`, 커미셔닝·presence=모바일 전용 플러그인(§11-11; 생체/Passkey 플러그인 없음 — critical=비밀번호 재입력 §12-1).

## 13. 평면도 공간배치 인프라 (공간 기하 — 설계 ✅ 완결 / 구현 post-MVP 이연, 3종 공유, 2026-06-21 · **JSON 전용 개정 2026-06-29**)

> **상태(§11-9 원장):** 설계 **✅ 완결**(본 §13 전체 + §13-6 forward-spec). "post-MVP"는 구현 시점만 가리키며, 화면·계약·데이터 모델은 여기서 확정됐으므로 시각화·구현이 가능하다.
>
> **구현(2026-06-29):** 백엔드 + live-bound **구현·검증 완료** — gateway.db **마이그레이션 v10**(`floorplan` JSON·`device_placement`) + HTTP 핸들러(`GET/PUT/DELETE /api/floorplan`·**`GET /api/placements`**(전체 핀 좌표, geometry와 분리된 read 2026-06-29)·`PUT/DELETE /api/devices/{node}/placement`, 전부 resident) + `DeleteSpaceTx` **G1 가드**(`ErrSpaceHasDevices`→409) + 경량 JSON 검증. **live-bound 3단**(§13-6): ①게이트웨이가 쓰기 직후 `floorplan_changed`(signal-only `{type,scope,version|node_id,action}`)를 **전용 Redis 채널** `omnihub:event:home:floorplan_changed`에 발행 — 구 설계의 "profile_updated 폴딩"은 그 채널이 agent/messenger 전용 proto라 **전용 채널로 정정**(원리는 동일=기존 WS 팬아웃 재사용) ②게이트웨이 goroutine이 구독→`broadcastToAll`로 전 대시보드 WS 클라 팬아웃 ③`@omnihub/ui WSFloorplanChangedMsg` + 수신 클라가 **scope-aware refetch**(`geometry`→`GET /api/floorplan` · `placement`→`GET /api/placements` — geometry 재-fetch 회피, churn 격리)(wallpad 배선·web devUI 표시). 검증=`db_test.go`(round-trip·version·G1 가드·HTTP RawMessage·placement 분기·**publish 신호 miniredis**) + 라이브(컨테이너 PUT→채널 신호 실증). 프론트 오서링 = `setup.tsx` 스텝4(공간 POST→`space_id`→geometry `PUT /api/floorplan`, 이름·devices 제외) + 템플릿 `plan.json` 스테이징(§13-7). **잔여(이연)**: `/admin/spaces`·월패드·**웹 기기 패널**(웹 surface=**기기 패널 뷰 토글 그리드⇄평면도**, §11-6 확정 2026-06-29) **FloorplanView 렌더 surface**(✅ **구현 2026-06-29**: `@omnihub/ui FloorplanView`(미터 viewBox·상태 틴트·핀) + 홈 DevicePane 토글 + `/admin/spaces` 기기 배치 드래그 + 목록·평면도 편집 모드(✅ 2026-06-29); **월패드 ✅ 배선 완료(2026-06-30)** — `ControlCanvas` 평면도 1차 뷰(있으면 기본·풀캔버스)+그리드 폴백, 핀 직접제어(on/off)·방 클릭→그리드, `onFloorplan{scope}` live-sync, `store` 주입 핀 조립) · 편집 로드 시 `space_id↔이름` hydrate(✅ 평면도 편집) · placement↔space_id **자동 연결**(✅ 2026-06-29 — 핀을 방에 드롭 시 그 공간으로 자동배정) · **잔여=sandbox 로드·post-MVP 자산(템플릿/작도·아이콘 SVG)뿐**.
>
> **2026-06-29 개정 — 이미지 BLOB → 구조화 geometry JSON 전용.** 평면도를 불투명 이미지(업로드 SVG/래스터 BLOB)가 아니라 **구조화 벡터 JSON**(벽·방 폴리곤·문, 클라 렌더)으로 저장한다(근거·결정 §13-1). **좌표계 = 미터**(정규화 0~1 폐기 — 물리량 `wall.height/thickness`·`door.width`와 단위 일관). 기준 구현 = 기존 편집기(`frontend/web` setup 스텝4·sandbox + `packages/ui` `CartesianData`). **이미지 업로드 경로·서버 SVG sanitize·래스터 처리는 전면 폐기.** 아래 본문에서 이미지/BLOB/정규화 0~1을 언급하는 구절은 본 개정으로 대체된다.

기기를 아파트 평면도에 공간 배치로 표출한다. **소비 분기**: 월패드=풀 캔버스 평면도(1차 타깃·핀 직접제어·상태 표시, §2-1) · 웹=좁은 패널 개요/내비 보조(§11-6) · 모바일=제외(그리드만, 폰 협소 §12-5). **좌표 미설정·평면도 미작성 세대 = 그리드 폴백**(graceful degrade — 평면도는 순수 enhancement). **MVP 출시는 카드 그리드**, 평면도는 구현 트랙에서 가산. **모바일 제외 불변(2026-06-30 옵션 A 재확인)**: 모바일은 평면도를 만지지 않되, **공간 배정 시 Gateway가 centroid에 핀을 자동배치**(placement 부재 & 해당 공간에 평면도 방 존재 시)해 기기가 월패드/웹 평면도에 자동 등장한다(§12-3 A seam). 핀의 소비자=월패드/웹.

**구성 3요소**: ① 평면도 geometry JSON(세대당 1장 단일 원자 문서 — canvas 치수 + points + walls + doors + 방 폴리곤, 단층 전제) · ② 기기 핀 좌표(x/y, 미터 — 별도 `device_placement`) · ③ 방 영역(방 폴리곤, geometry JSON에 포함 — 결정 1).

### 1) geometry JSON 계약 (✅ 확정 2026-06-29 — 이미지 BLOB 폐기)
*   **구조화 벡터 JSON 전용**: 평면도=선화라 벡터가 최적인데, 불투명 SVG/래스터 BLOB 대신 **구조화 JSON**으로 저장해 클라가 SVG/Canvas로 렌더한다. 이점: ① 테마 `currentColor`·다크모드·방 하이라이트·기기 상태 오버레이가 자연(아이콘 canon과 동일 벡터 파이프라인) ② **서버 공격 표면 제거** — SVG XSS sanitize(`<script>`·`foreignObject`·이벤트핸들러·외부 ref)·래스터 디코드/다운스케일/EXIF 전부 불요. 대신 경량 **JSON 스키마 검증**(좌표 유한성·범위·폴리곤 점수·페이로드 상한)만 둔다.
*   **트레이드오프(수용)**: 임의 실측 도면(세대주가 찍은 분양 도면 사진·외부 SVG 반입)은 **미지원**. 평면도는 **템플릿 선택 또는 편집기 작도(방·벽 그리기)로만** 생성한다. 비용은 프론트 편집기(폴리곤/벽 작도)로 이동하고 백엔드/보안은 단순해진다.
*   **좌표계 = 미터(정규화 0~1 폐기)**: 모델에 환원 불가 물리량(`wall.height`·`wall.thickness`·`door.width`)이 있어 위치만 0~1 정규화하면 단위 혼합이 된다 → **전부 미터**(0.5m 그리드 스냅). geometry JSON과 `device_placement`가 **동일 좌표 공간**을 공유한다. 표시 종횡비는 canvas `width`/`height`(미터)로 결정, 앱이 letterbox 매핑(월패드 풀·웹 축소 동일 좌표).
*   **데이터 모델 = `CartesianData`(기준 구현 `packages/ui`)**: `{ width, height, points{id→{x,y}}, walls[{id,from,to,thickness,height}], doors[{id,name,type,x,y,angle,width}], rooms[{id,space_id,corners[pointId]}] }`. walls·rooms가 **공유 `points` 풀**을 참조(벽·방 모서리 정점 공유)하므로 **단일 원자 문서**로 저장한다(분할 저장 시 공유 풀이 끊김 — §13-6). **방 이름은 doc에 저장하지 않고** `space_id`로 `spaces` 테이블에서 해석(정본 단일화 — 편집기는 로드 시 hydrate). `devices`는 이 doc에 넣지 않고 별도(`device_placement`·런타임 churn 분리).

### 2) 레이어드 렌더링 모델 (✅ 확정)
```
레이어 3: 기기 핀 (상태별 빛남·탭 제어) ──── 앱 렌더(x/y 미터)
레이어 2: 방 영역 틴트 (방 폴리곤) ───────── 앱 렌더(geometry JSON rooms)
레이어 1: 평면도 벽·문 geometry ─────────── 앱 렌더(geometry JSON walls/doors → SVG/Canvas, currentColor)
레이어 0: 앱 테마 표면 (월패드 글래스 §2 / 다크) ─ 앱 제공
```
평면도가 구조화 JSON이라 **모든 레이어를 앱이 렌더**(업로드 이미지 없음) → 배경·상태 틴트·선 색을 앱이 통제(`currentColor` 테마 융화), geometry JSON은 **순수 좌표·치수 데이터만** 제공 → 관심사 분리.

### 3) 기하 범위 = B (벽·문 + 기기 핀 + 방영역, ✅ 결정 1 확정 2026-06-21 · JSON 개정 2026-06-29)
**벽·문 geometry + 기기 핀 + 방 영역**(방=폴리곤 `corners[]`, `space_id` 매핑). 방 영역이 ① 웹 드릴다운 줌 타깃 ② 월패드 방별 상태 틴트 ③ 핀↔방 기하 유도(보조 신호 §13-6)를 제공. (A 핀만은 웹에서 "작은 핀 직접 탭"=너무작게 재발이라 폐기.) 방 영역은 JSON 개정으로 **사각 bbox → 임의 폴리곤**(L자 거실 등 표현 가능, 공유 `points` 풀 참조).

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

*   ✅ **스키마 (2026-06-29 JSON 전용 개정 — gateway.db v2 가산, 기존 `spaces`·`device_registrations` 불변)**: **하이브리드 저장소 — `spaces`(식별·이름, 기존) + `floorplan`(단일 원자 geometry JSON 문서) + `device_placement`(핀 x/y, 미터)**. geometry는 **하나의 JSON 문서로 원자 저장**(walls·rooms가 공유 `points` 풀을 참조 → 분할 저장 시 풀이 끊기고 부분 실패 불일치 위험; §13-1 데이터 모델). 구 `space_geometry` 테이블은 **폐기**(방 폴리곤이 floorplan JSON `rooms[].corners[]`에 흡수). 셋 다 **선택적**(미설정=그리드 폴백, 평면도는 순수 enhancement).
    ```sql
    -- 평면도 geometry (세대당 1장 — 단일 원자 JSON 문서, 단일세대 단일 행)
    CREATE TABLE floorplan (
      id         INTEGER PRIMARY KEY CHECK (id = 1),  -- 단일 행 강제
      data       TEXT    NOT NULL,                    -- CartesianData JSON(canvas{width,height}·points·walls·doors·rooms[{space_id,corners}]), 좌표=미터, 방 이름 미포함(spaces에서 해석)
      version    INTEGER NOT NULL DEFAULT 1,          -- 교체 시 +1 (스냅샷 동기·캐시 무효화)
      updated_at TEXT    NOT NULL                     -- ISO 8601
    );  -- 저장=INSERT OR REPLACE(version=기존+1, 전체 문서 원자 교체), 삭제=DELETE → 그리드 폴백
    -- 기기 핀 좌표 (핀=node 단위, ep 아님 → 별도 테이블; device_registrations PK는 (node_id,ep)라 컬럼가산 시 다엔드포인트 중복)
    CREATE TABLE device_placement (
      node_id TEXT PRIMARY KEY,                       -- device_registrations.node_id 참조(노드 전체 제거 시 앱이 orphan 정리)
      x       REAL NOT NULL,                          -- 미터(floorplan canvas 좌표 공간 공유). 검증: 유한·0≤x≤canvas.width
      y       REAL NOT NULL                           -- 미터. 검증: 유한·0≤y≤canvas.height
    );
    ```
    *   **canon `device-types.json` `{en,ko}` → `{en,ko,icon}` 확장**(DB 아닌 `packages/device-canon` 정적 자산 — §13-6-③). `icon`=안정 키("bulb"·"lock" 등), 실 SVG는 `@omnihub/ui`. 폴백 2-tier: device_type icon → role icon → 제네릭(§13-5·§5 graceful degrade 일관).
*   ✅ **오서링·라우트 (2026-06-29 JSON 개정, `/admin/spaces`(M3) 확장)**: 인가 = **전부 `omnihub:resident`**(평면도=순수 enhancement·그리드 폴백 상존·재작도 용이라 삭제도 저위험 → critical 마찰 불요).
    | 메서드·라우트 | 인가 | 설명 |
    |---|---|---|
    | `GET /api/floorplan` | resident | geometry **JSON** 반환(`{data, version}`). JSON은 경량이라 홈 프로필 스냅샷 **인라인 가능**(별도 바이너리 엔드포인트·ETag 불요) |
    | `PUT /api/floorplan` | resident | geometry **JSON 전체 원자 교체**(application/json). 서버 = **JSON 스키마 검증만**(좌표 유한성·canvas 범위·폴리곤 점수·페이로드 상한; SVG sanitize·래스터 처리 **없음**) 후 `INSERT OR REPLACE`, `version`+1 |
    | `DELETE /api/floorplan` | resident | geometry 삭제 → 그리드 폴백 |
    | `PUT /api/devices/{node}/placement` | resident | 핀 좌표 `{x,y}`(미터·node 단위 drop-commit). DELETE=핀 제거. **`space_id`는 자동 변경 안 함**(아래 정합성 규약) |
    *   **소비 계약 = live-bound(§11 원칙)**: 재오서링/핀이동이 월패드·웹에 라이브 전파. **구현 정정(2026-06-29, 상태노트 참조)**: 원안은 "geometry/핀을 `profile_updated`에 폴딩"이었으나 그 이벤트는 agent/messenger 소비 proto(HomeProfileResponse)라 floorplan을 싣기 부적합 → **전용 신호 채널** `omnihub:event:home:floorplan_changed`(signal-only) + 게이트웨이 WS 팬아웃으로 구현. 클라는 신호 수신 시 `GET /api/floorplan`으로 refetch(geometry 본문 미전송, 경량). 기존 device_state/commissioning_result WS 팬아웃과 동형이라 "추가 인프라 0" 정신은 유지.
    *   ✅ **기기↔방 정합성 규약 (2026-06-29 확정 — agent correctness 불변식)**: 한 사실("기기가 어느 방인가")에 쓰기 가능한 표현이 둘(`device_registrations.space_id` · 핀 좌표 기하)이라 **정본을 단일화**한다.
        *   **정본 = `space_id`(명시).** placement(x/y)는 **시각 오버레이일 뿐 방 소속의 정본이 아니다.** floorplan은 옵션(없으면 그리드 폴백)이므로 floorplan 없이 동작해야 하는 `space_id`가 정본이어야 한다. **agent는 항상 `space_id`만 읽어** 위치를 추론 → 핀이 어디 있든 추론 정확.
        *   **핀 드래그 → `space_id` 자동변경 금지.** 다른 방 폴리곤 안으로 핀을 옮기면 UI가 *제안*("이 기기를 〈방〉으로 옮길까요?"), 사용자 확인 시에만 `space_id`도 동시 기록(의도 기반 정렬). point-in-polygon 유도(`getDeviceRoomId`)는 **재배정 제안 보조 신호**로만 쓰고 진실 판정엔 안 씀.
        *   **방 폴리곤 편집으로 핀이 영역 밖** → 자동 재배정 안 함(`space_id` 유지), "이 기기가 더 이상 〈방〉 영역 안에 없습니다" **soft 힌트**만. divergence는 데이터 무결성 버그가 아니라 회복 가능한 UX 상태.
        *   **공간 삭제 = G1 가드(불변식: 등록 기기는 항상 유효 `space_id` 보유).** 배정 기기가 있는 공간은 **삭제 거부(`409`, "기기 N대를 먼저 다른 공간으로 이동하세요")**. 기존 `DeleteSpaceTx`의 `UPDATE device_registrations SET space_id='' WHERE space_id=?`(silent unassign)는 agent 위치 미상을 유발하므로 **제거**하고 가드로 교체. floorplan geometry의 해당 방 폴리곤은 (가드 통과 후) 다음 `PUT /api/floorplan` 전체 교체 시 자연 소멸.
    *   **오서링 UX**(`/admin/spaces` M3): 방 폴리곤/벽 작도(템플릿 로드 또는 직접 그리기) → 기기 핀 드래그(미할당 풀에서 배치). geometry 편집은 단일 `CartesianData` 인메모리 → **저장 시 `PUT /api/floorplan` 1콜(원자)** + 핀은 node별 `PUT …/placement`. 편집 화면은 **단일 통합 캔버스**(저장소 분해와 UI는 직교 — 화면 분리 없음). 미배치 기기·미작성 평면도=그리드 폴백 안내.
*   ✅ **아이콘/canon 설계 (2026-06-21 확정 — 자산 제작은 이연)**: §13-5 정책(SVG 강제·`currentColor`·2-tier 폴백) 위에 다음을 확정.
    *   **canon 스키마 확장**: `device-types.json` 각 엔트리 `{en,ko}` → **`{en,ko,icon?}`**(`icon` optional). **`icon`=공유 아이콘 키**(device_type별 1:1 아님) — 변종은 같은 키 재사용으로 ~91 device_type을 작은 큐레이션 세트(~25키)가 커버. 예: `256/257/268/269 ColorTemperature… → "bulb"`, `266/267 → "plug"`, `259/260/261/271/272 → "switch"`, `10/11 → "lock"`, `514/515/560/561/574 → "blind"`, `769/778 → "thermostat"`, `322/324/325 → "camera"`, `321/323/326/328 → "doorbell"`. **`icon` 미지정(인프라 device_type: RootNode·OtaProvider·Aggregator 등)=role 폴백** → 제네릭(§5 graceful degrade 일관).
    *   **자산 규약(`@omnihub/ui`)**: 아이콘 키 1개 = SVG 1개(`currentColor` 단색·정사각 viewBox·평면도 핀/그리드 카드 공용). 3종 클라이언트 공유(§11-11). 키 네임스페이스=가전 도메인 안정 명칭(`bulb`·`plug`·`switch`·`lock`·`blind`·`thermostat`·`fan`·`ac`·`air`·`sensor-motion`·`sensor-contact`·`sensor-climate`·`sensor-leak`·`sensor-smoke`·`camera`·`doorbell`·`speaker`·`tv`·`washer`·`dryer`·`dishwasher`·`fridge`·`oven`·`cooktop`·`vacuum`·`evse`·`meter`·`valve` 등).
    *   **자산 제작 완료(2026-06-21)**: ① `device-types.json` `icon` 키 배선 완료(76 device_type 매핑·`_meta.icon_policy` 주석, 인프라/모호 15종=role 폴백) ② 키별 SVG 41종 제작(`packages/device-canon/icons/{key}.svg`, currentColor 24×24) ③ role 폴백 아이콘(`target`/`controller`/`sensor`/`generic`) 포함. 컨택트시트 렌더 검증.

### 7) 평면도 템플릿 라이브러리 — bootstrap 공간 등록 (설계 ✅ 완결 2026-06-21 / JSON 개정 2026-06-29 / 구현 post-MVP)

> **백엔드 영향 0.** 템플릿은 **순수 프론트 정적 자산 + 기존 §13-6 라우트 재사용**이라 신규 백엔드 계약이 없다(Gateway는 템플릿을 모름 — template-agnostic). geometry 의존이라 **구현 post-MVP**(§13 평면도와 동반). MVP 템플릿은 방 이름만(D19 "기본 아파트 템플릿 제안")이고, 본 절은 그 **+벽·방 폴리곤 geometry 상위집합**.

*   **목적**: bootstrap **공간 등록**(setup §11-12 스텝3)을 **템플릿 선택**으로 — 템플릿 = `{벽·방 폴리곤 geometry + 기본 이름}` 번들(`plan.json`)이라, 선택 시 공간·영역·평면도가 한 번에 구성되고 세대주는 이름·영역만 다듬는다. (JSON 개정으로 **"자기 이미지 업로드" 경로는 폐기** — 임의 이미지 반입 미지원, §13-1. 직접 작도는 편집기 경로로 흡수.)
*   **라이브러리 = 프론트 정적 자산, `web` 컨테이너 온디맨드 서빙(2026-06-22 정련 — §5 배포 전략)**: 아이콘(빌드 번들)과 달리 템플릿은 **오서링 1회**라 각 빌드에 동봉하지 않고 **web 정적 컨테이너 공유 경로에서 fetch**한다. 예 `/assets/floorplan-templates/{id}/plan.json` — 웹(`/setup`)·월패드 셋업이 **한 copy를 공유 fetch**(새 ingress의 web 컨테이너가 두 빌드+`/assets` 호스팅; **모바일은 평면도 미오서링이라 미참조**). 소스는 모노레포(`packages/floorplan-templates/`)에 두고 **배포 시 web 정적 디렉터리로 복사**. **자체 제작**(분양 평면도는 저작물 → 라인아트 자체 드로잉). 라이브러리 관리 = 파일 편집(아키타입 ~5–15종: 84㎡ 3bay 판상형 등). gateway는 여전히 template-agnostic(백엔드 무변경).
    *   **`plan.json` 규격**: `CartesianData` 형식(좌표=**미터**) + 방별 `default_name`. 예: `{ "label":"84㎡ 3bay 판상형", "width":11.5, "height":8.3, "points":{…}, "walls":[…], "doors":[…], "rooms":[{"id":"r1","default_name":"거실","corners":["p1","p2","p3","p4"]}] }`. 기존 `{plan.svg, zones.json}` 2파일 분리는 **단일 `plan.json`으로 통합**(좌표계 일관·SVG 수작업 제거).
*   **선택 흐름 = 기존 §13-6 라우트 재사용(신규 백엔드 0)**: 프론트가 선택 템플릿을 읽어 ① 방별 `default_name` → **`POST /api/spaces`**(세대주 수정 가능, 서버 발급 `space_id` 수신) ② walls·doors·rooms(`default_name`→방금 받은 `space_id`로 치환) → **`PUT /api/floorplan`** geometry JSON **1콜 원자 저장**. 기존 3콜(BLOB+spaces+geometry)이 **spaces 등록 + floorplan 1콜**로 단순화.
*   **핀 좌표는 항상 사후 오서링**: bootstrap 시점엔 기기가 커미셔닝 전이라 핀 불가. 템플릿은 *벽·방영역+방이름*까지만, 기기 핀(`device_placement`)은 기기 추가 후 `/admin/spaces`(§13-6).
