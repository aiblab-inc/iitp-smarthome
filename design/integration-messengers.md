# 메신저 통합 설계 (Telegram & Discord)

> 관련 문서: [auth.md](auth.md), [ipc-contracts.md](ipc-contracts.md)

> ⚠️ **구현 현황: 전체 미구현 (계획 단계)**  
> 메신저 서비스 코드(`services/messenger/` 등)가 존재하지 않는다. Redis 채널 `omnihub:event:notify:dispatch`는 어디서도 발행/구독되지 않는다. 아래 내용은 설계 계획 문서다.

---

## 1. 아키텍처 개요

메신저 서비스는 외부 메신저 API와 OmniHub 내부망(Redis UDS + gRPC)을 연결하는 어댑터 역할을 수행한다. 독립된 Python 서비스로 동작한다.

```
[ Telegram API / Discord API ]
        │ HTTPS/WSS
        ▼
[ Messenger Service (Python) ]
        │
        ├── 인바운드: AgentService.Chat gRPC → agent-grpc.sock
        └── 아웃바운드: Redis SUBSCRIBE omnihub:event:notify:dispatch
```

**중요:** 메신저 봇은 Tyk API Gateway를 거치지 않는다. 따라서 인바운드 경로에 `X-User-*` 신뢰 헤더가 존재하지 않는다. 신원 확인은 auth-core S2S SDK를 통해 직접 수행한다.

---

## 2. 신원 확인 공통 흐름

> **신원 바인딩 = aib-auth 프로필 (D23-4 N1, `messenger_links` 폐기):** 메신저 외부 ID는 별도 SQLite가 아니라 사용자의 **aib-auth `profileData.accounts`**(provider 맵 `{telegram, discord, ...}`)에 보관한다(웹 self-assert, §2.3). Gateway가 이를 **민감정보 제외 투영** `omnihub:state:home:messenger_routing`(Hash {user_id→{accounts, quiet_start, quiet_end}}, `redis-keys.md`)으로 미러링하고, Messenger는 이 투영만 읽어 양방향을 해석한다. Messenger는 **무상태**다(자체 SQLite 없음).

### 2.1 인바운드 — 메신저 → Agent

```
telegramId / discordId 수신 (메신저 API webhook/long-poll)
  → Messenger: messenger_routing 투영의 로컬 역색인 (provider, external_id) → user_id
               (기동·profile_updated 시 HGETALL로 인덱스 재구성. per-message S2S 없음)
  → 미등록: 요청 거부 ("등록되지 않은 사용자입니다.")
  → 성공:  state:home:messenger_active[user_id] = {channel, ts} 갱신 (last-active, §6.2/N3)
           → S2S getUserScopes(user_id)로 요청 시점 scopes 획득 (§2.5)
           → ChatRequest{message, user: User{id, scopes}, session_id} 구성
           → AgentService.Chat gRPC 호출 (agent-grpc.sock, Server Streaming, 60초 deadline)
           → 스트리밍 토큰 수신 → 메신저로 실시간 전달
```

### 2.2 아웃바운드 — Agent 알림 → 메신저

```
Redis SUBSCRIBE omnihub:event:notify:dispatch
  → NotificationEvent{target_user_id, message, severity}
  → messenger_routing[target_user_id].accounts 조회 (forward)
  → 미조회(연동 계정 없음): 경고 로그 후 skip
  → 채널 선택 (N3):
      severity=critical → 연동된 전 채널 발송 (quiet hours 관통, §6.2)
      severity=normal   → messenger_active[user_id].channel(최근 대화처)에만
                          (없으면 연동된 것 중 1개). quiet hours 존중 (§6.2)
```

### 2.3 페어링 (웹 프로필 self-assert — D23-4 N1)

별도 OTT 페어링 플로우·`messenger_pairing`/`device_pairing` scope를 두지 않는다(둘 다 aib-auth v0.9.0 OTT enum 미존재였음 — auth.md §2.2). 바인딩은 **로그인 사용자가 웹에서 자기 프로필에 메신저 ID를 입력**하는 self-assert로 만든다.

```
① 사용자(웹 로그인) → Gateway: 프로필 편집 — accounts.telegram = "<telegramId>" (또는 discord)
② Gateway → aib-auth: profileData.accounts 갱신 (S2S)
   + 유일성 검사: 같은 (provider, external_id)를 다른 user_id가 이미 보유하면 거부 (1:1)
③ Gateway: messenger_routing 투영 갱신 + event:home:profile_updated 발행
④ Messenger: profile_updated 수신 → 역색인 재구성 (이후 그 ID의 인바운드 인식)
```

- **보안**: 모르는 외부 ID는 역색인 미스 → 인바운드 거부(§5). 멤버만 자기 프로필 편집 가능하므로 외부인 차단은 충분(공개 봇 위협 차단). 텔레그램 계정 *소유 증명*까지 필요하면 봇-OTT 검증을 후속 옵션으로 둘 수 있으나 단일 세대 기본은 self-assert.
- **저장 위치**: 메신저 ID는 **aib-auth `profileData.accounts`가 정본**(통합 신원). `gateway.db`·Messenger 자체 SQLite에 두지 않는다(`messenger_links` 폐기). 민감정보 제외 투영만 Messenger가 소비.
- **해제·정리(N2)**: 프로필에서 계정 제거 → 투영 갱신 → 바인딩 소멸. **사용자(멤버) 삭제 시 프로필째 사라져 자동 정리**(별도 cleanup 불요).

### 2.4 세션 관리

메신저의 `chat_id` 또는 채널 ID를 Agent의 `session_id`(=`thread_id`)와 매핑하여 대화 맥락을 유지한다.

### 2.5 역할(Role) 인가

Messenger는 역할을 캐시·동기화하지 않는다. owner/member 인가가 필요한 경로는 요청 시점의 auth scope(`X-User-Scopes`)를 신뢰한다(role 캐시 컬럼·동기화 채널 불요).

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
    telegram_id = str(update.effective_user.id)

    # 신원 역조회 (messenger_routing 투영의 로컬 역색인 — SQLite 없음, §2.1)
    user_id = routing_index.get(("telegram", telegram_id))
    if not user_id:
        await update.message.reply_text("등록되지 않은 사용자입니다.")
        return

    await redis.hset("omnihub:state:home:messenger_active", user_id,
                     json.dumps({"channel": "telegram", "ts": now_iso()}))  # last-active (N3)
    session_id = f"tg-{telegram_id}"
    scopes = await s2s_client.getUserScopes(user_id)  # 요청 시점 scope (§2.5)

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
    await bot.send_message(chat_id=tg_id, text=event.message)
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
  ├── 인바운드: discord_user_id 추출 → messenger_routing 투영 역색인 → AgentService.Chat gRPC
  └── 아웃바운드: Redis SUBSCRIBE notification → messenger_routing 투영 조회 → Discord API 발송
```

### 4.2 인바운드 처리

```python
@client.event
async def on_message(message: discord.Message):
    if message.author.bot:
        return

    discord_id = str(message.author.id)

    # 신원 역조회 (messenger_routing 투영 로컬 역색인 — telegram과 동형, §2.1)
    user_id = routing_index.get(("discord", discord_id))
    if not user_id:
        await message.reply("등록되지 않은 사용자입니다.")
        return

    await redis.hset("omnihub:state:home:messenger_active", user_id,
                     json.dumps({"channel": "discord", "ts": now_iso()}))  # last-active (N3)
    session_id = f"dc-{message.channel.id}"   # ⚠️ 길드 채널 공유 시 맥락 누수 — per-user 격리는 N7에서 확정
    scopes = await s2s_client.getUserScopes(user_id)  # 요청 시점 scope (§2.5)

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
    await user.send(embed=embed)   # DM (per-user)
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
4. **세션 격리:** 각 메신저 채널/DM은 독립된 `session_id`를 가지며 대화 맥락이 혼용되지 않는다.

---

## 6. 옴니채널 조율 및 알림/조작 중복 방지 (Omni-channel Coordination)

웹 UI 대시보드와 메신저 봇의 두 인터페이스 채널 간에 발생하는 상태 불일치, 조작 지연, 동일 알림 동시 폭격에 의한 혼동을 예방하기 위해 아래의 조율 메커니즘을 강제한다.

### 6.1 인라인 키보드 중복 클릭 방지 (Telegram/Discord Edit API)
제안 상태 실시간 푸시는 운영하지 않는다(UI는 `GetPendingSuggestions` RPC 폴링). 메신저 인라인 버튼은 **클릭 시점 lazy 검증**으로 중복 클릭을 막는다.
1. **클릭 시점 상태 확인**: 사용자가 메신저 "승인/거절" 버튼(`InlineKeyboardButton`)을 누르면, Messenger는 처리 전 Agent RPC로 해당 제안의 현재 상태를 조회한다.
2. **이미 처리된 제안**: 상태가 `approved`/`dismissed`이면 동작을 무시하고, **`editMessageReplyMarkup`/`editMessageText`**로 버튼을 소거하며 본문을 `[✔ 처리 완료됨]`으로 교체한다. 과거 대화에 남은 버튼의 중복 클릭에 의한 오작동을 예방한다.

### 6.2 사용자 접속 맥락 인지형 알림 라우팅 (Context-aware Routing)
화면 브라우저와 모바일 폰이 동시에 소리내며 울리는 알림 폭격 피로도를 억제하기 위해, 사용자의 활성 웹소켓 접속 여부를 실시간 파악하여 알림 경로를 라우팅한다.

*   **재실(Home) 모드**: Gateway에 해당 사용자의 웹 브라우저 WebSocket 연결 상태가 활성(Active) 상태인 경우, 사용자가 대시보드 화면을 응시하고 있는 것으로 간주한다.
    *   *동작*: 단순 실시간 상태 변동 알림은 메신저 푸시를 최대 **5분간 보류(Hold)**하며 웹 UI 토스트로만 노출한다. 5분 이내 웹소켓 끊김 감지 시 보류된 알림을 메신저로 최종 릴레이한다.
*   **외출(Away) 모드**: Gateway WebSocket 연결 상태가 비활성(Inactive)인 경우, 모바일 외출 환경으로 판정하여 **즉시 1순위로 Telegram/Discord 메신저 푸시(Direct Push)**를 전송한다.
*   **긴급 바이패스**: 누수 감지, 화재 센서 발화, 도어락 긴급 강제 개방 등의 **크리티컬 경보 등급 알림**은 재실/외출 상태와 무관하게 모든 채널로 즉시 **동시 비집고 들어가는 강제 방송(Direct Broadcast)**을 시행한다. 판정 근거는 `NotificationEvent.severity = "critical"` 필드다(ipc-contracts.md §8.2) — 재실 5분 보류·quiet hours 존중은 `severity = "normal"`에만 적용된다.

