"""LOG_LEVEL env가 공유 로거 floor를 제어하는지 검증 (design/logging.md §1). pytest 미설치 → unittest."""
import contextlib
import io
import json
import logging
import os
import unittest

import structlog

from omnihub_shared.logger import _level_from_env, configure, get_logger


class TestEventField(unittest.TestCase):
    """CLAUDE.md 로깅 정본: `event=`(<도메인>.<동사>)는 핵심 질의 필드.
    structlog 메시지 파라미터 이름이 'event' 라 `log.X("메시지", event=...)`가 충돌(TypeError)하던
    회귀를 가드한다 — 공유 로거가 event= 를 필드로 수용하고 출력 JSON에 event/msg 둘 다 내야 한다."""

    def tearDown(self):
        # configure() 가 root 핸들러를 StringIO 로 바꿔둔 잔재가 다른 테스트 클래스로
        # 새지 않도록 정리(테스트 순서 의존 제거).
        structlog.reset_defaults()
        logging.getLogger().handlers = []

    def _emit(self, fn):
        buf = io.StringIO()
        structlog.reset_defaults()
        with contextlib.redirect_stdout(buf):
            configure()
            fn(get_logger("test"))
        line = buf.getvalue().strip().splitlines()[-1]
        return json.loads(line)

    def test_event_kwarg_does_not_collide(self):
        rec = self._emit(lambda log: log.info(
            "some message", node_id="n1", event="device.commissioned"))
        self.assertEqual(rec["msg"], "some message")
        self.assertEqual(rec["event"], "device.commissioned")   # 필드로 보존
        self.assertEqual(rec["node_id"], "n1")

    def test_event_kwarg_on_warning_and_error(self):
        for meth in ("warning", "error"):
            rec = self._emit(lambda log, m=meth: getattr(log, m)(
                "msg", event=f"x.{m}"))
            self.assertEqual(rec["msg"], "msg")
            self.assertEqual(rec["event"], f"x.{meth}")

    def test_plain_message_without_event_still_works(self):
        rec = self._emit(lambda log: log.info("plain", foo="bar"))
        self.assertEqual(rec["msg"], "plain")
        self.assertEqual(rec["foo"], "bar")
        self.assertNotIn("event", rec)   # event 미지정 시 필드 없음(msg만)

    def test_event_survives_foreign_prior_configure(self):
        """회귀(2026-06-29): 외부 의존성(langchain/langgraph 등)이 우리보다 *먼저*
        structlog.configure() 를 호출해도 get_logger 가 우리 wrapper 를 재확정하므로
        `event=` 가 충돌하지 않는다. 과거 `if not is_configured(): configure()` 가드는 이
        경로에서 기본 wrapper(make_filtering_bound_logger)로 굳어 agent liveness_refresh_loop
        가 `got multiple values for argument 'event'` 로 계속 실패했다. _emit 과 달리 여기선
        우리 configure() 를 명시 호출하지 않고 get_logger 의 자가구성에만 의존한다."""
        buf = io.StringIO()
        structlog.reset_defaults()
        structlog.configure()  # 의존성의 기본-wrapper 선구성 시뮬레이션 (is_configured()→True)
        with contextlib.redirect_stdout(buf):
            log = get_logger("agent")  # 우리 configure() 명시 호출 없음
            log.info("Dependency liveness changed",
                     health={"x": True}, event="service.liveness_changed")
        rec = json.loads(buf.getvalue().strip().splitlines()[-1])
        self.assertEqual(rec["msg"], "Dependency liveness changed")
        self.assertEqual(rec["event"], "service.liveness_changed")
        self.assertEqual(rec["health"], {"x": True})


class TestLevelFromEnv(unittest.TestCase):
    def setUp(self):
        self._saved = os.environ.get("LOG_LEVEL")

    def tearDown(self):
        if self._saved is None:
            os.environ.pop("LOG_LEVEL", None)
        else:
            os.environ["LOG_LEVEL"] = self._saved

    def test_mapping(self):
        cases = {
            "debug": logging.DEBUG,
            "DEBUG": logging.DEBUG,
            "info": logging.INFO,
            "warn": logging.WARNING,
            "warning": logging.WARNING,  # 별칭
            "error": logging.ERROR,
            "": logging.INFO,       # 빈값 → 기본
            "bogus": logging.INFO,  # 미인식 → 기본
        }
        for val, want in cases.items():
            os.environ["LOG_LEVEL"] = val
            self.assertEqual(_level_from_env(), want, f"LOG_LEVEL={val!r}")
        os.environ.pop("LOG_LEVEL", None)
        self.assertEqual(_level_from_env(), logging.INFO)  # 미설정

    def test_configure_applies_floor(self):
        os.environ["LOG_LEVEL"] = "debug"
        configure()
        self.assertEqual(logging.getLogger().level, logging.DEBUG)
        os.environ["LOG_LEVEL"] = "warn"
        configure()
        self.assertEqual(logging.getLogger().level, logging.WARNING)


if __name__ == "__main__":
    unittest.main()
