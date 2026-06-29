# OmniHub Messenger 서비스 — 운영 런북

외부 메신저(Telegram·Discord)와 OmniHub 내부망(Redis + gRPC)을 잇는 **무상태 어댑터**.
단일 코드베이스(`core/` 공유) + provider별 프로세스 2개(`telegram_bot`·`discord_bot`).
**개인 DM 전용**(그룹/채널 무시, N7). chat 인가 scope는 `omnihub:resident` 하드코딩
(critical은 구조적 미지원 — 승급은 웹 전용). 정본 설계 = [`design/integration-messengers.md`](../../design/integration-messengers.md).

메신저를 **이용하려면** ① 봇 토큰 2종 발급(운영자) + ② 세대원 계정 바인딩이 모두 필요하다.

---

## 1. Telegram 봇 토큰 — @BotFather

1. 텔레그램에서 **@BotFather** 검색 → 대화 시작
2. `/newbot`
3. 봇 **표시 이름** 입력 (예: `OmniHub Home`)
4. 봇 **username** 입력 — 반드시 `bot`으로 끝나야 함 (예: `omnihub_home_bot`)
5. BotFather가 **토큰** 발급 → 형식 `123456789:AAH...` ← `TELEGRAM_BOT_TOKEN`
6. (선택) `/setdescription`·`/setuserpic` 등. DM만 쓰므로 privacy 기본값 그대로 둔다.

> 토큰 분실/유출 시 BotFather `/token`(재조회) · `/revoke`(재발급).

## 2. Discord 봇 토큰 — Developer Portal

1. <https://discord.com/developers/applications> → **New Application** (이름 입력)
2. 좌측 **Bot** 탭 → **Reset Token** → 토큰 복사 ← `DISCORD_BOT_TOKEN`
3. **★필수★ Privileged Gateway Intents → `MESSAGE CONTENT INTENT` 토글 ON**
   - 코드가 `intents.message_content=True`로 DM 본문을 읽는다. 꺼져 있으면 메시지 내용이
     **빈 값**으로 도착해 동작하지 않는다.
4. (DM 수신 조건) 사용자가 봇에게 DM을 보내려면 **봇과 같은 서버를 공유**해야 한다 →
   **OAuth2 → URL Generator**에서 `scope=bot` 선택 후 생성된 초대 URL로 **세대원이 있는 서버에 봇 초대**.
5. 사용자 **Discord ID**: 설정 → 고급 → **개발자 모드 ON** → 프로필 우클릭 → **ID 복사**.

---

## 3. OmniHub 주입 및 기동

토큰은 **커밋 금지** — `.env`(미커밋) 또는 셸 env로 주입한다.

```bash
# .env
TELEGRAM_BOT_TOKEN=123456789:AAH...
DISCORD_BOT_TOKEN=MTraskj...
```

메신저는 기본 비활성(leaf·profile gated) → 프로파일로 기동한다.

```bash
docker compose --profile messenger up -d
```

> 토큰 부재 시 서비스는 **구조 부팅만**(health·manifest·consumer 등록) 하고 인바운드/발송은
> 이연된다. 토큰을 넣어야 라이브 동작한다.

환경변수 요약:

| 서비스 | 필수 env | 비고 |
|---|---|---|
| `messenger-telegram` | `TELEGRAM_BOT_TOKEN` | BotFather 발급 |
| `messenger-discord` | `DISCORD_BOT_TOKEN` | Developer Portal 발급 + **Message Content Intent ON** |
| 공통 | `REDIS_ADDR`, `OMNIHUB_AGENT_GRPC` | compose 기본 주입(core-net) |

> S2S 자격(`S2S_CLIENT_ID/SECRET`)은 **불요** — chat scope는 `omnihub:resident` 하드코딩이라
> aib-auth 통신이 없다(2026-06-24, `core/chat.py` 참조).

---

## 4. 세대원 계정 바인딩 (필수 — 없으면 인바운드 거부)

봇 토큰만으로는 부족하다. **각 세대원이 자기 메신저 ID를 OmniHub 웹 프로필에 self-assert**해야
봇이 그 사람을 인식한다(`profileData.accounts` → `state:home:messenger_routing` 투영 →
Messenger 로컬 역색인). 미등록 ID의 인바운드는 **거부**된다.

- 웹 구성원 관리(M6)·`/profile`에서 `account_telegram = <내 telegram_id>` / `account_discord = <내 discord_id>` 등록(평탄 정의 필드 — Gateway가 messenger_routing 투영 시 nested accounts로 조립)
- **telegram_id 확인**: 봇에 아무 메시지나 보낸 뒤 로그 `external_id` 확인, 또는 `@userinfobot` 조회
- **discord_id 확인**: 위 §2-5 (개발자 모드 → ID 복사)

---

## 5. 동작 확인

1. 봇과 **DM** 시작 (텔레그램=봇에게 `/start`, 디스코드=봇에 DM)
2. "거실 불 켜줘" 등 자연어 전송 → Agent 응답이 DM으로 스트리밍 누적 후 일괄 도착
3. 그룹/채널 메시지는 **무시**(DM 전용, N7)

---

## 권한 경계

메신저 chat의 인가 scope = `omnihub:resident` 하드코딩 → **기기 제어·자동화 가능**,
**critical(기기/공간 DELETE·게스트 도어 PIN 등)은 구조적 불가**(승급 표면 없음 — 웹 전용).
근거·seam(groups 도입 시 재도입)은 `design/integration-messengers.md §2.5`.
