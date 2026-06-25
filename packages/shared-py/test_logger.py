"""LOG_LEVEL env가 공유 로거 floor를 제어하는지 검증 (design/logging.md §1). pytest 미설치 → unittest."""
import logging
import os
import unittest

from omnihub_shared.logger import _level_from_env, configure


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
