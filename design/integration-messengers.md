# 메신저 통합 설계 (Telegram & Discord)

> 최종 업데이트: 2026-05-26  
> 관련 문서: [auth.md](auth.md), [ipc-contracts.md](ipc-contracts.md)

> ⚠️ **구현 현황: 전체 미구현 (계획 단계)**  
> 메신저 서비스 코드(`services/messenger/` 등)가 존재하지 않는다. Redis 채널 `omnihub:event:agent:notification` 및 `omnihub:event:gateway:user_role_updated`는 어디서도 발행/구독되지 않는다. 아래 내용은 설계 계획 문서다.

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
        └── 아웃바운드: Redis SUBSCRIBE omnihub:event:agent:notification
```

**중요:** 메신저 봇은 Tyk API Gateway를 거치지 않는다. 따라서 인바운드 경로에 `X-User-*` 신뢰 헤더가 존재하지 않는다. 신원 확인은 auth-core S2S SDK를 통해 직접 수행한다.

---

## 2. 신원 확인 공통 흐름

### 2.1 인바운드 — 메신저 → Agent

```
telegramId / discordId 수신 (메신저 API webhook/long-poll)
  → Messenger SQLite: SELECT user_id, role FROM messenger_links
                       WHERE provider=? AND external_id=?
  → 미등록: 요청 거부 ("등록되지 않은 사용자입니다.")
  → 성공:  ChatRequest{message, user: User{id, role}, session_id} 구성
           → AgentService.Chat gRPC 호출 (agent-grpc.sock, Server Streaming, 60초 deadline)
           → 스트리밍 토큰 수신 → 메신저로 실시간 전달
```

### 2.2 아웃바운드 — Agent 알림 → 메신저

```
Redis SUBSCRIBE omnihub:event:agent:notification
  → NotificationEvent{target_user_id, message}
  → Messenger SQLite: SELECT external_id FROM messenger_links
                       WHERE provider=? AND user_id=?
  → 미조회: 경고 로그 후 skip
  → 성공:  해당 메신저 API로 발송
```

### 2.3 페어링 (OTT 기반)

자체 OTP 생성/관리 로직을 갖지 않는다. `auth-core` OTT 엔진을 사용한다.

```python
# S2S SDK 설정
from auth_server_sdk_python import AuthS2sClient
s2s_client = AuthS2sClient(base_url="http://localhost:3000")  # auth-core TCP 루프백
```

```
① 사용자 → Gateway 웹 UI: OTT 발급 요청
② Gateway → auth-core: POST /api/auth/ott/issue (Bearer)
   { "scope": "messenger_pairing", "tokenType": "UUID", "ttlSeconds": 300 }
   → OTT 반환 (5분 유효, user_id 즉시 바인딩)
③ 사용자 → 메신저 봇: OTT 코드 전송 (예: /link [OTT])
④ 봇 → auth-core S2S SDK: s2s_client.verifyOneTimeToken(token=ott, expectedScope="messenger_pairing")
   → result.active == True: result.user.id (auth-core user_id) 획득 + OTT 즉시 소멸 (Single-use)
   → 실패 / 만료: 거부
⑤ 봇 → Messenger SQLite: INSERT INTO messenger_links
       (provider, external_id, user_id, role, linked_at)
```

페어링 후 메신저 ID(`telegramId`/`discordId`)는 **Messenger 서비스 자체 SQLite** `messenger_links` 테이블에 저장된다. auth-core 동적 프로필이나 OmniHub `gateway.db`에는 저장하지 않는다.

### 2.4 세션 관리

메신저의 `chat_id` 또는 채널 ID를 Agent의 `session_id`(=`thread_id`)와 매핑하여 대화 맥락을 유지한다.

### 2.5 역할(Role) 실시간 동기화

사용자 역할(SYSTEM_ADMIN ↔ member) 변경 시, Gateway는 Redis Pub/Sub 채널 `omnihub:event:gateway:user_role_updated`로 아래의 직렬화된 이벤트를 발행한다. Messenger 서비스는 이를 실시간으로 구독(SUBSCRIBE)하여 캐시된 `role` 정보를 갱신한다.

* **발행 토픽**: `omnihub:event:gateway:user_role_updated`
* **페이로드**:
  ```json
  {
    "user_id": "auth-core-user-uuid",
    "role": "SYSTEM_ADMIN" or "member",
    "updated_at": "ISO-8601-timestamp"
  }
  ```
* **동작**: Messenger 서비스는 수신된 `user_id`를 기반으로 `messenger_links` 테이블의 `role` 필드를 즉시 `UPDATE`하여 실시간 인가 정합성을 유지한다.

---

## 3. Telegram 서비스

### 3.1 아키텍처

```
Telegram API (HTTPS)
  ↕ Long Polling / Webhook
Telegram Service (Python)
  ├── 인바운드: telegram_id 추출 → messenger_links SQLite 조회 → AgentService.Chat gRPC
  └── 아웃바운드: Redis SUBSCRIBE notification → messenger_links SQLite 조회 → Telegram API 발송
```

### 3.2 인바운드 처리

```python
async def handle_telegram_message(update: Update):
    telegram_id = str(update.effective_user.id)

    # 신원 역조회 (Messenger SQLite)
    user = await db.fetchrow(
        "SELECT user_id, role FROM messenger_links WHERE provider='telegram' AND external_id=?",
        telegram_id
    )
    if not user:
        await update.message.reply_text("등록되지 않은 사용자입니다.")
        return

    session_id = f"tg-{telegram_id}"

    # AgentService.Chat Server Streaming
    async for response in agent_stub.Chat(ChatRequest(
        message=update.effective_message.text,
        user=User(id=user["user_id"], role=user["role"]),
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
    row = await db.fetchrow(
        "SELECT external_id FROM messenger_links WHERE provider='telegram' AND user_id=?",
        event.target_user_id
    )
    if not row:
        logger.warning("telegramId not found for user %s", event.target_user_id)
        return
    await bot.send_message(chat_id=row["external_id"], text=event.message)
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
  ├── 인바운드: discord_user_id 추출 → messenger_links SQLite 조회 → AgentService.Chat gRPC
  └── 아웃바운드: Redis SUBSCRIBE notification → messenger_links SQLite 조회 → Discord API 발송
```

### 4.2 인바운드 처리

```python
@client.event
async def on_message(message: discord.Message):
    if message.author.bot:
        return

    discord_id = str(message.author.id)

    # 신원 역조회 (Messenger SQLite)
    user = await db.fetchrow(
        "SELECT user_id, role FROM messenger_links WHERE provider='discord' AND external_id=?",
        discord_id
    )
    if not user:
        await message.reply("등록되지 않은 사용자입니다.")
        return

    session_id = f"dc-{message.channel.id}"

    # AgentService.Chat Server Streaming
    full_response = ""
    async for response in agent_stub.Chat(ChatRequest(
        message=message.content,
        user=User(id=user["user_id"], role=user["role"]),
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
    row = await db.fetchrow(
        "SELECT external_id FROM messenger_links WHERE provider='discord' AND user_id=?",
        event.target_user_id
    )
    if not row:
        logger.warning("discordId not found for user %s", event.target_user_id)
        return
    user = await client.fetch_user(int(row["external_id"]))
    embed = discord.Embed(description=event.message, color=0x00aeff)
    await user.send(embed=embed)
```

### 4.4 기대 효과

- **다양한 UI 요소:** Rich Embed, 인라인 액션 버튼, 모달, 슬래시 커맨드로 스마트홈 카드 인터페이스 제공
- **강력한 권한 관리:** Discord 서버 역할 시스템과 결합하여 스마트홈 관리 위임 가능
- **플랫폼 확장성:** 텔레그램에 이어 Discord 추가로 사용자가 선호 채널을 직접 선택

---

## 5. 공통 보안 원칙

1. **화이트리스트:** Messenger SQLite `messenger_links`에 등록된 사용자만 시스템에 접근할 수 있다. OTT 페어링을 완료하지 않으면 모든 요청이 거부된다.
2. **`users` 테이블 없음:** 메신저 ID를 `gateway.db`나 auth-core 프로필에 저장하지 않는다. Messenger 서비스 자체 SQLite가 단일 관리 지점이다.
3. **Tyk 헤더 없음:** 메신저 봇 인바운드에는 `X-User-*` 헤더가 없으므로 로컬 DB 조회로만 신원을 확인한다.
4. **세션 격리:** 각 메신저 채널/DM은 독립된 `session_id`를 가지며 대화 맥락이 혼용되지 않는다.

---

## 6. 옴니채널 조율 및 알림/조작 중복 방지 (Omni-channel Coordination)

웹 UI 대시보드와 메신저 봇의 두 인터페이스 채널 간에 발생하는 상태 불일치, 조작 지연, 동일 알림 동시 폭격에 의한 혼동을 예방하기 위해 아래의 조율 메커니즘을 강제한다.

### 6.1 인라인 키보드 강제 무효화 및 동적 갱신 (Telegram/Discord Edit API)
1. **상태 변경 이벤트 감지**: 사용자가 웹 UI 또는 메신저 중 어느 곳에서든 자동화 제안(`sug-001`)이나 특정 제어에 대해 승인/거절을 수행하면, Agent는 `agent.db` SQLite의 제안 상태를 즉시 `approved` 또는 `dismissed` 상태로 갱신하고 Redis 채널 `omnihub:event:agent:suggestion_updated`로 상태 업데이트 이벤트를 발행한다.
2. **인라인 버튼 강제 소거**: 
   * Messenger 서비스는 이 이벤트를 즉시 수신하여 텔레그램 API인 **`editMessageReplyMarkup`** 또는 **`editMessageText`**를 백채널로 동기 호출한다.
   * 이미 발송된 텔레그램 메시지 속 "승인/거절" 인라인 버튼(`InlineKeyboardButton`)을 강제로 **완전 소거**하고, 메시지 본문을 `[✔ 승인 완료됨]`으로 강제 교체 업데이트한다.
   * 이로써 사용자가 과거 대화 기록에 남은 버튼을 중복 클릭하여 오작동이나 런타임 에러를 겪는 현상을 100% 예방한다.

### 6.2 사용자 접속 맥락 인지형 알림 라우팅 (Context-aware Routing)
화면 브라우저와 모바일 폰이 동시에 소리내며 울리는 알림 폭격 피로도를 억제하기 위해, 사용자의 활성 웹소켓 접속 여부를 실시간 파악하여 알림 경로를 라우팅한다.

*   **재실(Home) 모드**: Gateway에 해당 사용자의 웹 브라우저 WebSocket 연결 상태가 활성(Active) 상태인 경우, 사용자가 대시보드 화면을 응시하고 있는 것으로 간주한다.
    *   *동작*: 단순 실시간 상태 변동 알림은 메신저 푸시를 최대 **5분간 보류(Hold)**하며 웹 UI 토스트로만 노출한다. 5분 이내 웹소켓 끊김 감지 시 보류된 알림을 메신저로 최종 릴레이한다.
*   **외출(Away) 모드**: Gateway WebSocket 연결 상태가 비활성(Inactive)인 경우, 모바일 외출 환경으로 판정하여 **즉시 1순위로 Telegram/Discord 메신저 푸시(Direct Push)**를 전송한다.
*   **긴급 바이패스**: 누수 감지, 화재 센서 발화, 도어락 긴급 강제 개방 등의 **크리티컬 경보 등급 알림**은 재실/외출 상태와 무관하게 모든 채널로 즉시 **동시 비집고 들어가는 강제 방송(Direct Broadcast)**을 시행한다.

