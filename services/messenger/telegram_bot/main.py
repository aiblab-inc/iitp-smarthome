"""Telegram provider 서비스 (integration-messengers §3).

인바운드: DM(private) 전용(N7) → tg-{telegram_id} session → AgentService.Chat.
아웃바운드: normal pub/sub + critical Stream(provider group "telegram") → 평문 발송.
봇 토큰(TELEGRAM_BOT_TOKEN)=운영자 제공 — 부재 시 구조 부팅만(health/manifest/consumer),
인바운드·발송 라이브 이연(8a Kakao 동형). 평문 발송(§2.0 — discord=Embed).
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
PROVIDER = "telegram"


def _classify(exc) -> errors.SendError:
    """telegram SDK 예외 → E2 taxonomy(N4)."""
    import telegram.error as te
    if isinstance(exc, te.RetryAfter):
        return errors.SendError(errors.RATE_LIMITED, str(exc))
    if isinstance(exc, (te.InvalidToken,)):
        return errors.SendError(errors.AUTH_FAILED, str(exc))
    if isinstance(exc, te.Forbidden):  # 봇 차단·삭제된 계정 — permanent(stale-binding)
        return errors.SendError(errors.INVALID_RECIPIENT, str(exc))
    if isinstance(exc, te.TimedOut):
        return errors.SendError(errors.TIMEOUT, str(exc))
    if isinstance(exc, te.NetworkError):
        return errors.SendError(errors.UNAVAILABLE, str(exc))
    return errors.SendError(errors.UPSTREAM_ERROR, str(exc))


async def main():
    configure()
    runtime = Runtime(PROVIDER)
    token = os.getenv("TELEGRAM_BOT_TOKEN")
    app = None

    if token:
        from telegram import Update
        from telegram.ext import Application, MessageHandler, filters

        app = Application.builder().token(token).build()

        async def send_fn(external_id, message, severity):
            try:
                await app.bot.send_message(chat_id=int(external_id), text=message)
            except Exception as e:  # noqa: BLE001 — taxonomy 분류 후 재raise
                raise _classify(e) from e

        await runtime.start(send_fn)

        async def on_message(update: "Update", _context):
            # DM 전용(N7) — 그룹/채널 메시지는 1회 안내 후 무시(민감정보 누수 차단)
            if update.effective_chat is None or update.effective_chat.type != "private":
                if update.effective_message:
                    await update.effective_message.reply_text("개인 대화로 말씀해 주세요.")
                return
            external_id = str(update.effective_user.id)
            conversation_id = str(update.effective_chat.id)
            session_id = f"tg-{external_id}"
            text = update.effective_message.text or ""

            async def reply(msg):
                await update.effective_message.reply_text(msg)

            await runtime.handle_message(external_id, conversation_id, session_id, text, reply)

        app.add_handler(MessageHandler(filters.TEXT & ~filters.COMMAND, on_message))
        await app.initialize()
        await app.start()
        await app.updater.start_polling()
        log.info("telegram bot polling started")
    else:
        async def send_fn(external_id, message, severity):
            raise errors.SendError(errors.UNAVAILABLE, "TELEGRAM_BOT_TOKEN absent")
        log.warning("TELEGRAM_BOT_TOKEN 부재 — 구조 부팅만(인바운드/발송 라이브 이연)")
        await runtime.start(send_fn)

    # graceful 종료 대기
    stop = asyncio.Event()
    loop = asyncio.get_running_loop()
    for sig in (signal.SIGINT, signal.SIGTERM):
        with contextlib.suppress(NotImplementedError):
            loop.add_signal_handler(sig, stop.set)
    try:
        await stop.wait()
    finally:
        log.info("telegram service termination — graceful teardown")
        if app:
            with contextlib.suppress(Exception):
                await app.updater.stop()
                await app.stop()
                await app.shutdown()
        await runtime.teardown()


if __name__ == "__main__":
    try:
        asyncio.run(main())
    except KeyboardInterrupt:
        log.info("telegram service stopped by user")
