"""Discord provider 서비스 (integration-messengers §4).

인바운드: DM(DMChannel) 전용(N7) → dc-{author.id} session → AgentService.Chat.
아웃바운드: normal pub/sub + critical Stream(provider group "discord") → DM Rich Embed 발송.
전제(N7): 세대 비공개 서버 1개에 봇 초대 + 구성원 가입(봇 DM 배관) + Message Content Intent(privileged).
봇 토큰(DISCORD_BOT_TOKEN)=운영자 제공 — 부재 시 구조 부팅만, 인바운드·발송 라이브 이연.
"""
import os
import sys
import signal
import asyncio
import contextlib

sys.path.insert(0, os.path.abspath(os.path.join(os.path.dirname(__file__), "../../../packages/shared-py")))
sys.path.insert(0, os.path.abspath(os.path.join(os.path.dirname(__file__), "..")))

from omnihub_shared.logger import configure, get_logger

from core import errors
from core.runtime import Runtime

log = get_logger("messenger")
PROVIDER = "discord"
EMBED_COLOR = 0x00AEFF


def _classify(exc) -> errors.SendError:
    """discord SDK 예외 → E2 taxonomy(N4)."""
    import discord
    if isinstance(exc, discord.Forbidden):  # 봇 차단·DM 불가 — permanent(stale-binding)
        return errors.SendError(errors.INVALID_RECIPIENT, str(exc))
    if isinstance(exc, discord.LoginFailure):
        return errors.SendError(errors.AUTH_FAILED, str(exc))
    if isinstance(exc, discord.HTTPException):
        status = getattr(exc, "status", 0) or 0
        if status == 429:
            return errors.SendError(errors.RATE_LIMITED, str(exc))
        if status:
            return errors.SendError(errors.upstream_http(status), str(exc))
        return errors.SendError(errors.UPSTREAM_ERROR, str(exc))
    return errors.SendError(errors.UPSTREAM_ERROR, str(exc))


async def main():
    configure()
    runtime = Runtime(PROVIDER)
    token = os.getenv("DISCORD_BOT_TOKEN")
    client = None
    client_task = None

    if token:
        import discord

        intents = discord.Intents.default()
        intents.message_content = True  # privileged — DM 본문 수신(N7)
        intents.dm_messages = True
        client = discord.Client(intents=intents)

        async def send_fn(external_id, message, severity):
            try:
                user = await client.fetch_user(int(external_id))
                embed = discord.Embed(description=message, color=EMBED_COLOR)
                await user.send(embed=embed)  # per-user DM
            except Exception as e:  # noqa: BLE001
                raise _classify(e) from e

        @client.event
        async def on_message(message: "discord.Message"):
            if message.author.bot:
                return
            # DM 전용(N7) — 길드 채널 메시지는 1회 안내 후 무시(공유 채널 회신=민감정보 누수)
            if not isinstance(message.channel, discord.DMChannel):
                with contextlib.suppress(Exception):
                    await message.reply("개인 DM으로 말씀해 주세요.")
                return
            external_id = str(message.author.id)
            conversation_id = str(message.author.id)
            session_id = f"dc-{message.author.id}"  # per-user(N7 — DMChannel author=대화상대)
            text = message.content or ""

            async def reply(msg):
                await message.reply(msg)

            await runtime.handle_message(external_id, conversation_id, session_id, text, reply)

        await runtime.start(send_fn)
        client_task = asyncio.create_task(client.start(token))
        log.info("discord client starting")
    else:
        async def send_fn(external_id, message, severity):
            raise errors.SendError(errors.UNAVAILABLE, "DISCORD_BOT_TOKEN absent")
        log.warning("DISCORD_BOT_TOKEN 부재 — 구조 부팅만(인바운드/발송 라이브 이연)")
        await runtime.start(send_fn)

    stop = asyncio.Event()
    loop = asyncio.get_running_loop()
    for sig in (signal.SIGINT, signal.SIGTERM):
        with contextlib.suppress(NotImplementedError):
            loop.add_signal_handler(sig, stop.set)

    # 워치독: client.start() Task 가 예외/조기종료로 끝나면(LoginFailure·intents 거부·WS 단절 등)
    # stop 을 set 해 메인 루프(await stop.wait())의 영구 hang(좀비 — heartbeat 는 정상 보고하나
    # inbound 불능·critical 알림 PEL 무한 누적)을 막는다. 종료 후 프로세스 재시작(compose)에 위임.
    if client_task is not None:
        def _on_client_done(t: "asyncio.Task"):
            if not t.cancelled() and t.exception() is not None:
                log.error("discord client task terminated — triggering shutdown",
                          err=str(t.exception()), event="messenger.discord_client_down")
            stop.set()
        client_task.add_done_callback(_on_client_done)

    try:
        await stop.wait()
    finally:
        log.info("discord service termination — graceful teardown")
        if client is not None:
            with contextlib.suppress(Exception):
                await client.close()
        if client_task is not None:
            with contextlib.suppress(asyncio.CancelledError, Exception):
                client_task.cancel()
                await client_task
        await runtime.teardown()


if __name__ == "__main__":
    try:
        asyncio.run(main())
    except KeyboardInterrupt:
        log.info("discord service stopped by user")
