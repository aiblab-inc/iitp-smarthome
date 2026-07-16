# 메신저 통합 설계 (Telegram & Discord)

> 관련 문서: [auth.md](auth.md), [ipc-contracts.md](ipc-contracts.md)

> **구현 현황: 구현 완료**  
> 메신저 서비스(`services/messenger/`)는 본문 규격대로 구현됨 — fan-out 채널 선택(N3)·quiet hours·critical durable Stream(N5)·WS-hold(N6)·무상태 신원/세션/trace. Telegram·Discord 양 봇 동작. (2026-06-24: 인가 scope=`omnihub:resident` 하드코딩으로 변경, S2S getUserScopes 제거 — §2.5.)  
> **⬜ D31(2026-07-14 설계 확정): 배포·토큰 프로비저닝을 compose env 에서 Supervisor `managed` 클래스로 이관**(§7) — 구현 미착수.

---

## 1. 아키텍처 개요

메신저 서비스는 외부 메신저 API와 OmniHub 내부망(Redis(TCP) + gRPC)을 연결하는 어댑터 역할을 수행한다. 독립된 Python 서비스로 동작한다.

```
[ Telegram API / Discord API ]
        │ HTTPS/WSS
        ▼
[ Messenger Service (Python) ]
        │
        ├── 인바운드: AgentService.Chat gRPC → agent:50052
        └── 아웃바운드: Redis SUBSCRIBE omnihub:event:notify:dispatch
```

**중요:** 메신저 봇은 Tyk API Gateway를 거치지 않는다. 따라서 인바운드 경로에 `X-User-*` 신뢰 헤더가 존재하지 않는다. **S2S 미사용**(2026-06-24): 신원은 `messenger_routing` 투영 역색인으로 확인하고(§2.1), 인가 scope 는 `omnihub:resident` 하드코딩이다(§2.5 — S2S getUserScopes 폐기). **Tyk 미경유라 trace의 `X-Request-Id`도 없다 → Messenger가 루트 trace를 생성**한다(`correlation_id`=chat/conversation id로 사용자 메시지 연속성, `request_id`=메시지당 신규) → `ChatRequest` gRPC metadata로 전파(D23-6 X5, `ipc-contracts.md §8.5`).

**Messenger = 순수 transport (텍스트 작성 책임 상위, N8)**: Messenger는 본문을 렌더링하지 않는다 — 채팅 응답 본문은 **Agent(LLM)**가 작성(스트리밍 토큰)하고, notify 본문은 **automation-engine 템플릿**(`render_template`)이 작성한 `NotificationEvent.message`다. Messenger는 그 텍스트를 채널 포맷으로 감싸 전달만 한다(telegram=평문, discord=Embed). 토큰 스트리밍은 두 provider 모두 **누적 후 완료 시 일괄 발송**(텔레그램·디스코드 모두 부분-메시지 실시간 스트리밍 미사용 — §3.2·§4.2).

---

## 2. 신원 확인 공통 흐름

> **신원 바인딩 = aib-auth 프로필 (D23-4 N1, `messenger_links` 폐기):** 메신저 외부 ID는 별도 SQLite가 아니라 사용자의 **aib-auth `profileData.accounts`**(provider 맵 `{telegram, discord, ...}`)에 보관한다(웹 self-assert, §2.3). Gateway가 이를 **민감정보 제외 투영** `omnihub:state:home:messenger_routing`(Hash {user_id→{accounts, quiet_start, quiet_end}}, `redis-keys.md`)으로 미러링하고, Messenger는 이 투영만 읽어 양방향을 해석한다. Messenger는 **무상태**다(자체 SQLite 없음).

### 2.1 인바운드 — 메신저 → Agent

```
telegramId / discordId 수신 (메신저 API webhook/long-poll)
  → Messenger: messenger_routing 투영의 로컬 역색인 (provider, external_id) → user_id
               (기동·profile_updated 시 HGETALL로 인덱스 재구성. S2S 없음)
  → 미등록: 요청 거부 ("등록되지 않은 사용자입니다.")
  → 성공:  state:home:messenger_active[user_id] = {channel, ts} 갱신 (last-active, §6.2/N3)
           → scope=omnihub:resident 하드코딩 (S2S 없음, §2.5)
           → ChatRequest{message, user: User{id, scopes}, session_id} 구성
           → AgentService.Chat gRPC 호출 (agent:50052, Server Streaming, 60초 deadline)
           → 스트리밍 토큰 수신 → 메신저로 실시간 전달
           → Agent↓(gRPC UNAVAILABLE): "점검 중입니다" 정제 메시지로 회신 (raw 오류 노출 금지 — D23-6 X3 §8.4)
```

### 2.2 아웃바운드 — Agent 알림 → 메신저

```
두 substrate 동시 소비 (D23-4 N5, severity가 transport를 가름):
  ① normal:   Redis SUBSCRIBE omnihub:event:notify:dispatch   (ephemeral, best-effort)
  ② critical: XREADGROUP <provider> omnihub:stream:notify:dispatch  (durable, ack/redeliver — §2.7)
  → NotificationEvent{target_user_id, message, severity}
  → messenger_routing[target_user_id].accounts 조회 (forward)
  → 미조회(연동 계정 없음): 경고 로그 후 skip (critical은 XACK — 도달 대상 없음)
  → 채널 선택 (N3):
      severity=critical → 연동된 전 채널 발송 (quiet hours 관통, §6.2). 보류 우회 즉시 발송.
      severity=normal   → messenger_active[user_id].channel(최근 대화처)에만
                          (없으면 연동된 것 중 1개). quiet hours 존중 (§6.2)
                          ※ "없으면 1개" 결정론(D22-8b): 두 provider 서비스가 독립이라 공유 상태에서
                            중복·누락 없이 같은 선택을 하려면 **고정 우선순위 tiebreak = telegram > discord**
                            (last-active 부재/무효 시 사용자 연동분 중 최상위 1개만 발송). 향후 web
                            consumer group 추가 시 이 우선순위 표에 편입.
  → WS-active 보류 (N6, normal만, §6.2):
      ws_active:{user_id} EXISTS → 5분 보류(held-list). ws_active_changed=inactive 시 flush /
        만료 시 ws_active 재확인(active=drop·inactive=발송)
      부재 → 즉시 발송
```

### 2.3 페어링 (웹 프로필 self-assert — D23-4 N1)

별도 OTT 페어링 플로우·`messenger_pairing`/`device_pairing` scope를 두지 않는다(둘 다 aib-auth OTT enum 미존재였음 — auth.md §2.2). 바인딩은 **로그인 사용자가 웹에서 자기 프로필에 메신저 ID를 입력**하는 self-assert로 만든다.

```
① 사용자(웹 로그인) → Gateway: 프로필 편집 — account_telegram = "<telegramId>" (또는 account_discord)
② Gateway → aib-auth: profileData 평탄 키 account_telegram·account_discord 갱신 (S2S, 다른 필드와 동일)
   + 유일성 검사: 같은 (provider, external_id)를 다른 user_id가 이미 보유하면 거부 (1:1)
③ Gateway: 평탄 키를 nested accounts 로 조립해 messenger_routing 투영 갱신 + event:home:profile_updated 발행
④ Messenger: profile_updated 수신 → 역색인 재구성 (이후 그 ID의 인바운드 인식)
```

- **보안**: 모르는 외부 ID는 역색인 미스 → 인바운드 거부(§5). 멤버만 자기 프로필 편집 가능하므로 외부인 차단은 충분(공개 봇 위협 차단). 텔레그램 계정 *소유 증명*까지 필요하면 봇-OTT 검증을 후속 옵션으로 둘 수 있으나 단일 세대 기본은 self-assert.
- **저장 위치**: 메신저 ID는 **aib-auth profile 평탄 키 `account_telegram`·`account_discord`가 정본**(통합 신원·정의 필드, 2026-06-29 평탄화). `gateway.db`·Messenger 자체 SQLite에 두지 않는다(`messenger_links` 폐기). Gateway 가 nested `accounts`로 조립한 민감정보 제외 투영만 Messenger가 소비.
- **해제·정리(N2)**: 프로필에서 계정 제거 → 투영 갱신 → 바인딩 소멸. **사용자(멤버) 삭제 시 프로필째 사라져 자동 정리**(별도 cleanup 불요).

### 2.4 세션 관리

**user 단위로** `session_id`(=`thread_id`)를 키잉한다 — telegram=`tg-{telegram_id}`, discord=`dc-{author.id}`(DM이라 author=대화상대). **채널/길드 ID로 키잉하지 않는다**(N7 — 길드 채널 키잉은 다중 사용자 thread 공유로 맥락 누수). 대화는 사적 DM에서만 일어나므로 user별 session = 채널별 session이 일치한다.

### 2.5 인가 scope (N8 — 2026-06-24 getUserScopes 폐기)

**인가 scope = `["omnihub:resident"]` 하드코딩.** Messenger는 역할을 캐시·동기화하지 않으며, S2S `getUserScopes(user_id)` 조회도 하지 않는다. 인바운드 chat 의 `ChatRequest.user.scopes`에는 상수 `_RESIDENT_SCOPES`(=`["omnihub:resident"]`)를 싣는다.

> **번복 명시**: 구 결정 "per-message S2S `getUserScopes(user_id)` 왕복 유지가 정답"(G5 백로그)은 **번복됨**(2026-06-24). 더 이상 `/internal/users/{id}/scopes`를 호출하지 않는다.

근거 3개:
- **① 메신저는 critical 을 구조적으로 지원 안 함**: 메신저 경로는 active-only 이고 승급 표면(`/auth/token/elevate` PIN/MFA·패스키)이 아예 없다(승급은 웹 UI 전용). 따라서 전달할 scope 는 항상 거주자 baseline 으로 고정이고, getUserScopes 의 `{active, elevatable}` 분리가 줄 정보가 없다.
- **② 단일 세대 균일 권한**: 등록자 전원이 균일하게 `omnihub:resident`(거주자)다(`project_aib_auth_single_household`). 사용자별 scope 분기가 없으므로 per-message 조회가 무의미하다.
- **③ S2S 인증 자체가 불가**: `messenger-s2s` 는 시드(`deploy/auth/config/omnihub-seed.json`) 비대상이다(9b8dd19). client_credentials 자격이 없어 getUserScopes 호출이 **실제로 동작한 적이 없다**(항상 빈 scope 로 graceful degrade). 따라서 S2S 의존 제거는 단순화이자 정합화다.

- **`omnihub:critical`은 메신저 경로로 승격 불가 (의도된 보안 경계, 불변)**: 승격 표면이 없어 고위험·파괴적 작업(게스트 도어 PIN·DELETE 기기/공간, `auth.md §157`)은 채팅 메신저로 발동되지 않는다(커미셔닝은 2026-06-22 resident 하향이나 메신저 노출 액션 자체가 아님). 명시적 보안 경계다(`auth.md §110`).
- **forward-spec(seam) — groups 재도입**: 수평 권한(groups)을 도입해 거주자 사이에 scope 가 분기되는 날, **per-message getUserScopes(또는 동등 scope 해석)를 재도입**한다. 현 하드코딩은 "단일 세대 균일 거주자" 전제의 산물이며, 그 전제가 깨지는 지점이 seam 이다.

### 2.6 아웃바운드 발송 실패 처리 (D23-4 N4)

각 provider 서비스가 외부 메신저 API 발송에 실패했을 때(§3.3/§4.3)의 공통 규약. 구 설계의 "로그+skip만"을 대체한다.

- **폴백은 신규 메커니즘을 만들지 않는다.** per-provider 독립 서비스라 한 서비스 안에서 "telegram 실패→discord 전환"은 불가(decoupled 모델 위반, 자기 transport만 앎).
  - **critical**: N3 fan-out(연동된 전 채널이 각자 독립 발송, §2.2)이 곧 이중화다. 한 채널이 죽어도 다른 채널이 독립 도달 → 별도 cross-channel 폴백 불필요.
  - **normal**: last-active 채널에만 발송하고, 아래 재시도까지 소진하면 **best-effort 손실을 수용한다**(정의상 normal — 무손실 보장 대상 아님).
- **재시도 = provider-local bounded, E2 taxonomy 재사용**(`svc-ext-tools.md §7`의 닫힌 분류를 두 번 만들지 않음):
  - **transient(재시도 대상)**: `rate_limited`·`upstream_*`·`unavailable` + 네트워크/timeout. → 짧은 지수 백오프로 bounded 재시도.
  - **permanent(즉시 중단)**: `auth_failed`(봇 토큰 무효)·invalid recipient(사용자가 봇을 차단·계정 삭제 → 해당 provider 401/403). → 재시도 무의미하므로 중단.
  - 재시도는 핸들러 인라인(짧은 백오프, 총합은 가입 deadline 마진 내). **권고 기본값**: 최대 3회 / 0.5s→1s→2s — 정확값은 D22 코드 소관(계약은 "bounded·E2 분류"). 재시도 중 프로세스 크래시로 인한 유실은 이 절이 아니라 N5(전달 내구성 substrate)가 처리한다.
- **재시도 소진 후 무손실 보장은 N5로 이연한다.** critical이 모든 채널에서 재시도까지 소진해 미도달한 경우의 durable 보장(ack/replay)은 N5 substrate 결정 사항이며, 그 메커니즘이 확정되기 전까지 N4는 escalation 로직을 두지 않는다.
- **emergency_contacts escalation은 범위 밖**이다. `emergency_contacts`(외부 contact·SMS/전화 모달리티 부재)는 새 전송 모달리티가 필요한 별도 미래 항목이지 N4 재시도 기능이 아니다. **이 미소비 때문에 프로필 필드 `emergency_contacts` 자체도 2026-06-29 스키마·폼에서 제거**(해당 escalation 기능 도입 시 필드와 함께 재추가).
- **permanent 실패 = stale-binding 신호**: 봇 차단·삭제된 계정으로 판정된 recipient는 `messenger_routing` 바인딩이 낡았다는 신호다. 경고 로그로 표면화한다(자동 정리·표면화 상세는 minor — N8 정렬).

### 2.7 critical 알림 전달 내구성 (D23-4 N5)

`severity`가 전송 **substrate**를 가른다(`redis-keys.md §6`). normal은 ephemeral pub/sub(§2.2 ①, best-effort — N4 손실 수용·§6.2 now-or-never)로 유지하고, **critical은 durable Redis Stream `omnihub:stream:notify:dispatch`** 로 전달해 구독자 부재·서비스 재시작 중 발화(화재·누수·도어락)의 무손실을 보장한다.

- **at-least-once + consumer-group fan-out (2단 경계 보존)**: Agent는 provider를 모른 채 단일 Stream에 `XADD` 1회(생산측). 각 provider 서비스가 **자기 이름의 consumer group**(`telegram`·`discord`·향후 `web`)을 자가 등록 — 모든 group이 모든 엔트리를 독립 수신해 pub/sub fan-out을 대체한다. (list-per-provider는 Agent가 transport를 알아야 해 2단 경계 위반 → Stream이 유일 정합.)
- **부트스트랩**: 각 provider가 기동 시 `XGROUP CREATE <provider> omnihub:stream:notify:dispatch $ MKSTREAM`(멱등, `BUSYGROUP` 무시). 기존 group은 재시작에도 잔존하므로 PEL·미독 백로그가 보존된다.
- **소비·ack 루프**:
  ```
  while True:
      # 1. 자기 PEL 재청구 (재시작·중단 복구) → 2. 신규(>)
      entries = XREADGROUP group=<provider> consumer=<id> streams={notify:dispatch: '>'} block=...
      for id, evt in entries:
          outcome = await deliver(evt)          # §3.3/§4.3 + §2.6 bounded 재시도
          if outcome in (SENT, PERMANENT, NO_RECIPIENT) or delivery_count(id) > K:
              XACK <stream> <provider> id        # 성공·봇차단(stale-binding 로그)·수신자부재·poison-cap
          # transient 소진(미-ack) → PEL 잔류 → 다음 XAUTOCLAIM sweep가 재시도
      XAUTOCLAIM <stream> <provider> <id> min-idle=<T> 0   # 가동 중 재전달 타이머
  ```
- **ack 정책**: ① 발송 성공 ② N4 permanent(봇 차단·삭제 → ack + stale-binding 로그) ③ 수신자 부재(연동 계정 없음) ④ **poison-cap K회 초과**에서 `XACK`. critical은 quiet/last-active를 우회하므로 "의도적 드롭" ack 경로는 없다.
- **poison/delivery-count cap K**: 재청구마다 전달 횟수를 세고 **K회 초과 시 dead-letter**(`XACK` + **Agent SQLite에 durable 기록** 후 중단). 비전달성 critical(poison payload·영구 5xx·버그)이 `XAUTOCLAIM`으로 무한 반복되는 것을 차단한다 — **N4가 N5로 이연한 "재시도 소진 후 종착"이 이 항목**이다. (dead-letter 정본=DB sink, Redis "audit Stream" 비의존 — D23-6 X1.)
- **내구성 경계 = retention + Redis 생존 전제 (D23-6 X1)**: `XACK`은 그 group의 PEL만 비우고, 엔트리는 `MAXLEN ~1000`(Agent가 `XADD` 시 인라인 trim) 전까지 잔존한다. 단일 세대 critical 볼륨은 미미해 사실상 수개월. **단 제어망 Redis는 비영속(AOF 없음, X1)** — 무손실 보장은 **"Redis 생존 + 소비자/메신저 재시작"** 범위까지다. **Redis 자체 유실은 카타스트로피 등급**(이벤트 파이프라인 전면 다운 → 다운 중 신규 critical 미생성, 복구 시 matter Active Scan 재독으로 진행 중 비상 재발화 → 창 내 일시 critical만 손실 수용). retention보다 오래 다운된 consumer는 trim된 분을 잃는다.
- **중복 허용**: 발송 성공 후 ack 전 크래시 시 같은 critical이 재전달될 수 있다(at-least-once). critical에선 **중복 ≫ 누락**이므로 수용한다.

---

## 3. Telegram 서비스

### 3.1 아키텍처

```
Telegram API (HTTPS)
  ↕ Long Polling / Webhook
Telegram Service (Python)
  ├── 인바운드: telegram_id 추출 → messenger_routing 투영 역색인 → AgentService.Chat gRPC
  └── 아웃바운드: Redis SUBSCRIBE notification → messenger_routing 투영 조회 → Telegram API 발송
```

### 3.2 인바운드 처리

```python
async def handle_telegram_message(update: Update):
    # DM 전용 (N7, discord와 동형): 그룹 채팅 메시지는 처리하지 않는다(공유 채널 회신=민감정보 누수).
    if update.effective_chat.type != "private":
        await update.message.reply_text("개인 대화로 말씀해 주세요.")   # 1회 안내 후 무시
        return
    telegram_id = str(update.effective_user.id)

    # 신원 역조회 (messenger_routing 투영의 로컬 역색인 — SQLite 없음, §2.1)
    user_id = routing_index.get(("telegram", telegram_id))
    if not user_id:
        await update.message.reply_text("등록되지 않은 사용자입니다.")
        return

    await redis.hset("omnihub:state:home:messenger_active", user_id,
                     json.dumps({"channel": "telegram", "ts": now_iso()}))  # last-active (N3)
    session_id = f"tg-{telegram_id}"
    scopes = ["omnihub:resident"]  # 하드코딩 (§2.5 — S2S getUserScopes 폐기, 단일 세대 균일 거주자)

    # AgentService.Chat Server Streaming
    async for response in agent_stub.Chat(ChatRequest(
        message=update.effective_message.text,
        user=User(id=user_id, scopes=scopes),
        session_id=session_id
    )):
        if response.HasField("token"):
            # 텔레그램은 스트리밍 미지원 → 토큰 누적 후 완료 시 일괄 발송
            buffer += response.token
        elif response.done:
            await update.message.reply_text(buffer)
```

### 3.3 아웃바운드 알림

```python
# normal=pub/sub 구독 / critical=Stream consumer-group 루프(§2.7)가 호출. 반환값으로 ack 판정.
async def handle_notification(event: NotificationEvent):
    routing = await get_routing(event.target_user_id)   # messenger_routing 투영
    tg_id = (routing or {}).get("accounts", {}).get("telegram")
    if not tg_id:
        return  # 이 사용자는 텔레그램 미연동 — skip (다른 provider 서비스가 처리)
    # 채널 선택 (N3): critical=전 채널 강제 / normal=last-active 채널에만
    if event.severity != "critical" and not _is_last_active(event.target_user_id, "telegram"):
        return
    if event.severity != "critical" and _in_quiet_hours(routing):  # quiet hours 존중 (§6.2)
        return
    # 발송 실패 처리 (§2.6 N4): E2 분류 기반 bounded 재시도.
    # transient(rate_limited·upstream_*·unavailable·네트워크/timeout)=지수 백오프 재시도,
    # permanent(auth_failed·봇 차단/삭제된 계정 → 401/403)=중단 + stale-binding 경고 로그.
    # normal은 소진 시 best-effort 손실 수용. critical 무손실 보장은 N5 substrate.
    await send_with_retry(lambda: bot.send_message(chat_id=tg_id, text=event.message),
                          provider="telegram", user_id=event.target_user_id)
```

### 3.4 기대 효과

- **외부 접근성:** VPN이나 포트포워딩 없이 외부에서 집안을 안전하게 제어
- **범용성:** 별도 앱 없이 텔레그램의 검증된 UI/UX 활용
- **확장성:** 커스텀 키보드, 인라인 버튼으로 자주 사용하는 기능 고도화 가능

---

## 4. Discord 서비스

### 4.1 아키텍처

```
Discord API (WSS/HTTPS)
  ↕ Discord Gateway WebSocket / REST
Discord Service (Python)
  ├── 인바운드: DM(DMChannel)만 처리 → discord_user_id 추출 → 역색인 → AgentService.Chat gRPC
  └── 아웃바운드: Redis SUBSCRIBE/XREAD notification → messenger_routing 투영 조회 → DM 발송
```

> **DM 전용 모델 + 공유 서버 전제 (N7)**: 상호작용은 **개인 DM 1:1**로만 한다(길드 채널 처리 안 함, §4.2). 단 Discord는 봇이 사용자에게 DM하려면 **봇과 사용자가 최소 1개 공통 서버(길드)를 공유**해야 한다(없으면 `user.send()`가 `Forbidden`). 따라서 온보딩 전제: **세대 비공개 Discord 서버 1개에 봇 초대 + 구성원 가입**(길드는 'DM 가능 전제'용 배관일 뿐, 대화는 DM에서). 구현: 봇에 **Message Content Intent**(privileged) 활성화 — DM 본문 수신용(단일 세대 비공개 봇은 검증 불요). 텔레그램은 이 전제가 없다(`/start`로 누구나 DM 개시).

### 4.2 인바운드 처리

```python
@client.event
async def on_message(message: discord.Message):
    if message.author.bot:
        return
    # DM 전용 (N7): 길드 채널 메시지는 처리하지 않는다 — 공유 채널 회신은 민감 상태(presence/health/device)
    #   를 채널 전원에게 노출(session 격리와 무관한 누수). 길드는 'DM 가능 전제'용 공유 서버일 뿐(§4.1).
    if not isinstance(message.channel, discord.DMChannel):
        await message.reply("개인 DM으로 말씀해 주세요.")   # 1회 안내 후 무시
        return

    discord_id = str(message.author.id)

    # 신원 역조회 (messenger_routing 투영 로컬 역색인 — telegram과 동형, §2.1)
    user_id = routing_index.get(("discord", discord_id))
    if not user_id:
        await message.reply("등록되지 않은 사용자입니다.")
        return

    await redis.hset("omnihub:state:home:messenger_active", user_id,
                     json.dumps({"channel": "discord", "ts": now_iso()}))  # last-active (N3)
    session_id = f"dc-{message.author.id}"   # per-user 격리 (telegram tg-{user}와 동형, N7 — DMChannel이라 author=대화상대)
    scopes = ["omnihub:resident"]  # 하드코딩 (§2.5 — S2S getUserScopes 폐기, 단일 세대 균일 거주자)

    # AgentService.Chat Server Streaming
    full_response = ""
    async for response in agent_stub.Chat(ChatRequest(
        message=message.content,
        user=User(id=user_id, scopes=scopes),
        session_id=session_id
    )):
        if response.HasField("token"):
            full_response += response.token
        elif response.done:
            await message.reply(full_response)
```

### 4.3 아웃바운드 알림 (Rich Embed)

```python
# normal=pub/sub 구독 / critical=Stream consumer-group 루프(§2.7)가 호출. 반환값으로 ack 판정.
async def handle_notification(event: NotificationEvent):
    routing = await get_routing(event.target_user_id)   # messenger_routing 투영
    dc_id = (routing or {}).get("accounts", {}).get("discord")
    if not dc_id:
        return  # 디스코드 미연동 — skip
    # 채널 선택 (N3): critical=전 채널 / normal=last-active에만 + quiet 존중
    if event.severity != "critical" and not _is_last_active(event.target_user_id, "discord"):
        return
    if event.severity != "critical" and _in_quiet_hours(routing):
        return
    user = await client.fetch_user(int(dc_id))
    embed = discord.Embed(description=event.message, color=0x00aeff)
    # 발송 실패 처리 (§2.6 N4): telegram과 동형 — E2 분류 bounded 재시도,
    # permanent(봇 차단/삭제)=중단+stale-binding 로그, normal 소진=best-effort 손실.
    await send_with_retry(lambda: user.send(embed=embed),   # DM (per-user)
                          provider="discord", user_id=event.target_user_id)
```

### 4.4 기대 효과

- **다양한 UI 요소:** Rich Embed, 인라인 액션 버튼, 모달, 슬래시 커맨드로 스마트홈 카드 인터페이스 제공
- **강력한 권한 관리:** Discord 서버 역할 시스템과 결합하여 스마트홈 관리 위임 가능
- **플랫폼 확장성:** 텔레그램에 이어 Discord 추가로 사용자가 선호 채널을 직접 선택

---

## 5. 공통 보안 원칙

1. **화이트리스트:** `profileData.accounts`에 메신저 ID가 등록된 멤버만 접근할 수 있다(`messenger_routing` 투영 역색인). 미등록 ID는 거부된다. 공개 봇이라도 외부인은 멤버 프로필에 자기 ID를 넣을 수 없어 차단된다.
2. **신원 단일 정본 = aib-auth:** 메신저 ID는 **aib-auth `profileData.accounts`**에 보관(통합 신원). `gateway.db`·Messenger 자체 SQLite(`messenger_links`)를 두지 않는다(D23-4 N1). Messenger는 무상태이며 민감정보 제외 투영(`messenger_routing`)만 소비한다.
3. **Tyk 헤더 없음:** 메신저 봇 인바운드에는 `X-User-*` 헤더가 없으므로 투영 역색인으로 신원을 확인한다.
4. **세션 격리(per-user, N7):** `session_id`를 **user 단위**로 키잉(telegram `tg-{user}`·discord `dc-{author.id}`)하고 상호작용을 **사적 DM 전용**으로 제한한다 — 길드/그룹 채널 메시지는 처리하지 않는다(채널 키잉의 thread 공유 맥락 누수 + 공유 채널 회신의 민감정보 노출 차단). 두 provider 동형.

---

## 6. 옴니채널 조율 및 알림/조작 중복 방지 (Omni-channel Coordination)

웹 UI 대시보드와 메신저 봇의 두 인터페이스 채널 간에 발생하는 상태 불일치, 조작 지연, 동일 알림 동시 폭격에 의한 혼동을 예방하기 위해 아래의 조율 메커니즘을 강제한다.

### 6.1 자동화 제안 = 통지 전용 (승인은 웹 UI)
자동화 제안은 메신저로 **정보성 텍스트 통지만** 전달한다(`notify:dispatch` → `"[자동화 제안] …"`). **승인/거절은 웹 UI에서만** 수행한다 — 정본 `automation-predictive.md §5`("메신저는 통지 전용"). 메신저는 연결정보 관리 + 텍스트 transport 역할이므로(§1·§27 "순수 transport"), 인라인 버튼·콜백 등 **인터랙티브 조작 UI를 제공하지 않는다**.

- 클라이언트 중복 클릭 안전성은 **백엔드 멱등**으로 보장된다: Agent `ApproveSuggestion`은 `pending_suggestions.status='pending'`인 제안만 처리하고, 이미 처리된 제안은 `NOT_FOUND`("already processed")로 거부한다(이중 룰 생성 없음). `RejectSuggestion`은 멱등 UPDATE.
- 웹 UI의 제안 카드 표시·중복클릭 방지(PENDING 상태머신)는 클라이언트 UX 레이어 소관(`frontend.md`).

### 6.2 사용자 접속 맥락 인지형 알림 라우팅 (Context-aware Routing, D23-4 N6)

화면 브라우저와 모바일 폰이 동시에 울리는 알림 폭격을 억제하기 위해, 사용자의 **WS-active**(대시보드 응시 = 인증 WebSocket 연결 활성, `redis-keys.md state:home:ws_active`) 여부로 normal 알림 경로를 라우팅한다.

> **용어**: 여기서 "WS-active/inactive"는 **대시보드 응시 여부**다 — G2의 "재실"(지오펜스 물리 재실, `state:home:presence`)과 **다른 개념**이다(혼용 금지).

**소유 분리(가용성 근거)**: Gateway가 WS-active 사실과 **웹 토스트 출구**를 소유(`svc-gateway.md` WS-active §), Messenger가 **메신저 transport의 보류·릴레이**를 소유한다. Gateway-중앙 라우터로 두지 않는 이유 — 그러면 사용자가 외출(웹 없음·메신저 유일 채널)일 때 Gateway 다운이 곧 normal 미도달이 된다. Messenger가 notify를 직접 소비하므로 그 경로는 Gateway와 독립 생존한다.

*   **WS-active 시 (대시보드 응시)**: Gateway가 웹 UI 토스트로 노출한다. Messenger(last-active provider)는 normal 메신저 푸시를 최대 **5분 보류(Hold)** — `ws_active:{user_id}` `EXISTS`=true면 user_id별 held-list에 적재(항목별 deadline +5분).
    *   *릴레이*: Messenger가 `event:home:ws_active_changed` 구독 → 해당 user **active→inactive** 수신 시 held-list를 flush(발송, §2.6 재시도 적용).
    *   *만료 = 재확인(blind-drop 금지)*: deadline 도달 시 `ws_active`를 재확인 — 여전히 active면 drop(웹서 봤다고 간주) / inactive(TTL 만료·Gateway 크래시 포함)면 발송. 누락된 전환 이벤트·크래시에 견고.
    *   *크래시 중 held 유실*은 best-effort(normal 손실 수용, N4·N5 일치).
*   **WS-inactive 시 (대시보드 미응시)**: Messenger가 즉시 메신저 푸시(Direct Push)한다(`ws_active` 부재).
*   **긴급 바이패스(critical)**: `NotificationEvent.severity = "critical"`은 WS-active와 무관하게 모든 채널 즉시 강제 방송 — Messenger는 보류 우회 즉시 발송(durable stream, N5), Gateway는 활성 WS에 웹 토스트(웹은 live-only·replay 없음). 재실 5분 보류·quiet hours 존중은 `severity = "normal"`에만 적용된다.

---

## 7. 배포·토큰 프로비저닝 — Supervisor `managed` 클래스 (D31, 설계 확정 2026-07-14 · 구현 ⬜)

> 정본 스펙 = `extension-lifecycle.md §11`(클래스 정의·델타·불변식·빌트인 엔트리). 본 절은 messenger 측 의미론만 다룬다.

**전제 사실**: Telegram·Discord 는 봇 **생성**의 프로그래매틱 API 를 제공하지 않는다(BotFather `/newbot`·Developer Portal 수동 절차). 따라서 동적화 범위 = **① 토큰 등록·게이트 기동(운영자 provision)** + **② 세대원↔봇 바인딩(§2.3 — 이미 동적)** 이고, 봇 생성 자체는 운영자 수동 전제가 불변이다.

### 7.1 토큰-게이트 라이프사이클

봇 토큰은 `.env`/compose env 가 아니라 **admin 웹 → Gateway → `Supervisor.Provision("messenger-{provider}", env)`**(in-band gRPC, Redis 미경유)로 등록하고, **Enable 시에만 core-net 컨테이너가 생성**된다(env 주입). 토큰 미등록 provider 는 컨테이너 자체가 없다 — "토큰이 있을 경우만 실행"이 provision-게이트로 성립.

- provider 2개는 **독립 엔트리**(`messenger-telegram`·`messenger-discord`) — 한쪽만 provision/enable 가능(현 compose profiles 의 단독 기동 대체).
- 토큰 회전 = `Disable → Provision(새 토큰) → Enable`(중지 상태 재-Provision 규약). 토큰 폐기 = `Remove`(critical — env 영구 삭제, 빌트인 엔트리는 `cataloged` 회귀).
- 인가: 토큰 등록·enable/disable = `omnihub:resident` / Remove = `omnihub:critical`.
- 토큰 정본 = `supervisor.db`(off-Redis 불변 — 비밀이 버스·투영에 실리지 않음, `messenger_routing` 민감정보-제외 원칙과 정합). Messenger 무상태 원칙 불변.
- compose 의 `messenger-telegram/discord` 서비스·`TELEGRAM_BOT_TOKEN`/`DISCORD_BOT_TOKEN` env 경로는 **제거**(이미지 build 는 빌드 스텝으로 잔존 — `extension-lifecycle.md §11` 이미지 공급).

### 7.2 후발 기동 의미론 (봇이 나중에 켜질 때)

- **바인딩(§2.3) 무변경·자동 소급**: 바인딩 정본은 aib-auth profile → `messenger_routing` 투영이고 Messenger 는 기동 시 `HGETALL` 로 역색인을 재구성하므로, **토큰 provision 이전에 만들어 둔 바인딩도 첫 기동에 전부 인식**된다. 순서 자유(바인딩 먼저든 토큰 먼저든).
- **critical Stream 은 소급 없음(수용)**: consumer group 은 첫 기동 시 `XGROUP CREATE <provider> … $ MKSTREAM`(§2.7)이라 **enable 이전에 발행된 critical 은 해당 provider 로 전달되지 않는다**. 채널이 존재하지 않던 시점의 알림이므로 의미상 자연스럽고, critical fan-out(N3)의 타 채널(웹 토스트 등)이 당시 도달을 담당한다. 이후 재시작부터는 group 잔존으로 PEL·백로그 보존(기존 §2.7 그대로).
- **`sys:health:{name}` 자가 SET 유지**(코어 동형) — Supervisor 는 컨테이너 actual 만 reconcile, liveness 신호는 현행 그대로.

