"""connect_sqlite() 가 모든 커넥션에 busy_timeout·foreign_keys 를 보장하는지 회귀 가드.
to_thread 병렬화가 unmask 할 SQLITE_BUSY·FK-off 를 차단한다.
실행(컨테이너 또는 venv): python test_connect_sqlite_pragmas.py"""
import os
import tempfile
import db


def test_connect_sqlite_sets_pragmas(monkeypatch=None):
    tmp = tempfile.mktemp(suffix=".db")
    os.environ["SQLITE_DB_PATH"] = tmp  # db 모듈이 env 로 경로를 읽는 경우 정합
    conn = db.connect_sqlite(tmp)
    busy = conn.execute("PRAGMA busy_timeout;").fetchone()[0]
    fk = conn.execute("PRAGMA foreign_keys;").fetchone()[0]
    conn.close()
    assert busy == 5000, f"busy_timeout 미설정: {busy}"
    assert fk == 1, f"foreign_keys 미설정: {fk}"


if __name__ == "__main__":
    test_connect_sqlite_sets_pragmas()
    print("OK")
