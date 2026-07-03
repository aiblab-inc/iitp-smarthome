"""tokens_per_sec 순수 계산 회귀 가드. 실행: python test_tokens_per_sec.py"""
import sys, pathlib
sys.path.insert(0, str(pathlib.Path(__file__).parent))
from run_eval import tokens_per_sec

def test_basic():
    assert tokens_per_sec({"completion_tokens": 100}, 2.0) == 50.0
def test_missing_usage():
    assert tokens_per_sec({}, 2.0) is None            # usage 부재 백엔드 graceful
def test_zero_elapsed():
    assert tokens_per_sec({"completion_tokens": 100}, 0.0) is None
def test_none_tokens():
    assert tokens_per_sec({"completion_tokens": None}, 2.0) is None

if __name__ == "__main__":
    test_basic(); test_missing_usage(); test_zero_elapsed(); test_none_tokens()
    print("OK — tokens_per_sec")
