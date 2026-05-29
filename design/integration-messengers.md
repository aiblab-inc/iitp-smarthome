# 메신저 통합 설계 (Telegram & Discord)

> 최종 업데이트: 2026-05-26  
> 관련 문서: [auth.md](auth.md), [ipc-contracts.md](ipc-contracts.md)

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

사용자 역할(owner ↔ member) 변경 시, Gateway는 Redis Pub/Sub 채널 `omnihub:event:gateway:user_role_updated`로 아래의 직렬화된 이벤트를 발행한다. Messenger 서비스는 이를 실시간으로 구독(SUBSCRIBE)하여 캐시된 `role` 정보를 갱신한다.

* **발행 토픽**: `omnihub:event:gateway:user_role_updated`
* **페이로드**:
  ```json
  {
    "user_id": "auth-core-user-uuid",
    "role": "owner" or "member",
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
