import os
import sqlite3
import time
from datetime import datetime, timezone

import duckdb

from omnihub_shared.logger import get_logger

log = get_logger("agent")

SQLITE_DB_PATH = "/tmp/omnihub/agent.db"
DUCKDB_PATH = "/tmp/omnihub/agent.duckdb"

# D22-2 마이그레이션 v1 baseline (Q8 — 전면 재작성).
# durable 테이블만 마이그레이션 대상(db-schema.md §3.6 · R14). 이후 변경은 v2+ 순번.
DURABLE_TABLES = (
    "automation_rules",
    "execution_history",
    "thread_registry",
    "pending_suggestions",
    "notification_dead_letter",
)

# v1 baseline DDL (db-schema.md §3.1~§3.5 정본)
BASELINE_V1 = [
    # §3.1 automation_rules — 3-클래스 액션 + notify 컬럼
    """
    CREATE TABLE automation_rules (
        id             TEXT    PRIMARY KEY,
        name           TEXT    NOT NULL,
        trigger_events TEXT    NOT NULL,
        action_type    TEXT    NOT NULL DEFAULT 'control'
                       CHECK (action_type IN ('control','notify','direct_control')),
        action         TEXT,
        severity       TEXT    CHECK (severity IN ('normal','critical')),
        audience       TEXT,
        dedup_field    TEXT,
        dedup_window   INTEGER,
        template       TEXT,
        seed_key       TEXT    UNIQUE,
        enabled        INTEGER NOT NULL DEFAULT 1,
        source         TEXT    NOT NULL DEFAULT 'user',
        created_at     TEXT    NOT NULL,
        updated_at     TEXT    NOT NULL
    );
    """,
    # §3.2 execution_history — rule_id FK 아님 + rule_name 스냅샷 (S4)
    """
    CREATE TABLE execution_history (
        id           TEXT    PRIMARY KEY,
        rule_id      TEXT    NOT NULL,
        rule_name    TEXT    NOT NULL,
        triggered_by TEXT    NOT NULL,
        executed_at  TEXT    NOT NULL,
        result       TEXT    NOT NULL
    );
    """,
    # §3.3 thread_registry — LangGraph 대화 스레드 활성 시각
    """
    CREATE TABLE thread_registry (
        thread_id      TEXT PRIMARY KEY,
        last_active_at TEXT NOT NULL
    );
    """,
    # §3.4 pending_suggestions — 자동화 제안 대기
    """
    CREATE TABLE pending_suggestions (
        id              TEXT PRIMARY KEY,
        created_at      TEXT NOT NULL,
        pattern_json    TEXT NOT NULL,
        suggestion_text TEXT NOT NULL,
        status          TEXT NOT NULL DEFAULT 'pending',
        expires_at      TEXT NOT NULL
    );
    """,
    # §3.5 notification_dead_letter — 전달불가 critical 알림 감사 sink (X1·N5)
    """
    CREATE TABLE notification_dead_letter (
        id             TEXT    PRIMARY KEY,
        stream_id      TEXT,
        target_user_id TEXT    NOT NULL,
        message        TEXT    NOT NULL,
        severity       TEXT    NOT NULL DEFAULT 'critical',
        delivery_count INTEGER NOT NULL,
        reason         TEXT    NOT NULL,
        correlation_id TEXT,
        failed_at      TEXT    NOT NULL
    );
    """,
]

# v2 — automation_rules 작성자 표시·감사 컬럼(권한 분리 아님 · nullable). 폼(웹) 경로만 채워짐;
# chat·suggestion·ext 시드 생성 룰은 NULL(actor 미상). 기존 v1 DB에도 ALTER 로 가산(데이터 보존).
AUTOMATION_ATTRIBUTION_V2 = [
    "ALTER TABLE automation_rules ADD COLUMN created_by TEXT;",
    "ALTER TABLE automation_rules ADD COLUMN updated_by TEXT;",
]

MIGRATIONS = [
    (1, BASELINE_V1),
    (2, AUTOMATION_ATTRIBUTION_V2),
]


def connect_sqlite(path: str = SQLITE_DB_PATH) -> sqlite3.Connection:
    """모든 SQLite 커넥션의 단일 진입점. 커넥션별 PRAGMA(busy_timeout·foreign_keys)를
    보장한다 — ad-hoc sqlite3.connect 는 이를 누락해, to_thread 병렬 쓰기에서 SQLITE_BUSY·
    FK 미적용을 유발한다(svc-agent.md 동시성 §). WAL 은 파일 영속이라 재설정 불요."""
    conn = sqlite3.connect(path)
    conn.execute("PRAGMA busy_timeout=5000;")
    conn.execute("PRAGMA foreign_keys=ON;")
    return conn


def duckdb_mutate(fn, *args, retries: int = 3):
    """DuckDB DELETE/UPDATE 등 mutate sync 함수를 TransactionException 재시도로 감싼다.
    같은 테이블 동시 mutate(self_heal·cleanup ↔ firehose INSERT)가 'Conflict on tuple
    deletion!' 를 낼 수 있으나 희소 경로라 소폭 재시도로 흡수(svc-agent.md 정책 실측 근거).
    append/read 경로는 호출 금지(무락)."""
    for attempt in range(retries):
        try:
            return fn(*args)
        except duckdb.TransactionException:
            if attempt == retries - 1:
                raise
            time.sleep(0.02 * (attempt + 1))


def init_databases():
    log.info("Initializing Agent databases")
    os.makedirs(os.path.dirname(SQLITE_DB_PATH), exist_ok=True)
    init_sqlite()
    init_duckdb()
    log.info("Agent databases initialized successfully")


def _is_pre_d22_schema(conn) -> bool:
    """pre-D22(구 스키마) DB 감지 — automation_rules가 존재하나 action_type 컬럼이 없으면 참."""
    cur = conn.execute(
        "SELECT name FROM sqlite_master WHERE type='table' AND name='automation_rules'"
    )
    if cur.fetchone() is None:
        return False  # 신규 DB — 리셋 불필요
    cols = {row[1] for row in conn.execute("PRAGMA table_info(automation_rules)")}
    return "action_type" not in cols


def _reset_durable_baseline(conn) -> None:
    """dev baseline 전면 재작성 (Q8 · G7 — DROP&CREATE).

    ⚠️ durable 테이블(automation_rules·execution_history·pending_suggestions·
    notification_dead_letter)을 파기한다. R14는 dev에서만 허용하고 "배포 세대
    데이터 파기 아님"을 명시하므로, 반드시 명시적 dev 게이트(OMNIHUB_DB_DEV_RESET=true)
    뒤에서만 호출한다(호출부 게이트 참조)."""
    log.warning("DB_DEV_RESET — dropping durable tables, rebuilding v1 baseline")
    for table in DURABLE_TABLES:
        conn.execute(f"DROP TABLE IF EXISTS {table};")
    conn.execute("DELETE FROM schema_migrations;")
    conn.commit()


def init_sqlite():
    log.info("Connecting to SQLite", path=SQLITE_DB_PATH)
    conn = connect_sqlite()
    try:
        conn.execute("PRAGMA journal_mode=WAL;")

        conn.execute("""
            CREATE TABLE IF NOT EXISTS schema_migrations (
                version    INTEGER PRIMARY KEY,
                applied_at TEXT NOT NULL
            );
        """)
        conn.commit()

        # pre-D22(구 스키마) DB 처리 — R14 안전: dev 게이트 없이는 절대 파기하지 않는다.
        if _is_pre_d22_schema(conn):
            if os.getenv("OMNIHUB_DB_DEV_RESET", "false").lower() == "true":
                _reset_durable_baseline(conn)
            else:
                raise RuntimeError(
                    "pre-D22 durable schema detected (automation_rules.action_type 부재). "
                    "마이그레이션 v1 baseline과 불일치 — 자동 파기 금지(R14: 배포 세대 데이터 보존). "
                    "dev에서 재구축하려면 OMNIHUB_DB_DEV_RESET=true 로 실행하라."
                )

        for version, statements in MIGRATIONS:
            cur = conn.execute(
                "SELECT 1 FROM schema_migrations WHERE version = ?", (version,)
            )
            if cur.fetchone() is not None:
                continue
            log.info("Applying SQLite migration", version=version)
            try:
                for stmt in statements:
                    conn.execute(stmt)
                conn.execute(
                    "INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)",
                    (version, datetime.now(timezone.utc).isoformat()),
                )
                conn.commit()
                log.info("Applied SQLite migration", version=version)
            except Exception as e:
                conn.rollback()
                raise RuntimeError(f"Failed SQLite migration version {version}: {e}")
    finally:
        conn.close()


def init_duckdb():
    """DuckDB는 휘발·파생이라 마이그레이션 비대상 — 재생성(R14·G7). sensor_view는 정본 갱신."""
    log.info("Connecting to DuckDB", path=DUCKDB_PATH)
    conn = duckdb.connect(DUCKDB_PATH)
    try:
        # §4.1 device_state_log
        conn.execute("""
            CREATE TABLE IF NOT EXISTS device_state_log (
                ts          TIMESTAMPTZ NOT NULL,
                node_id     TEXT NOT NULL,
                endpoint_id INTEGER NOT NULL,
                cluster_id  INTEGER NOT NULL,
                attribute   TEXT NOT NULL,
                value       TEXT NOT NULL,
                source      TEXT NOT NULL DEFAULT 'user'
            );
        """)

        # §4.2 extension_log
        conn.execute("""
            CREATE TABLE IF NOT EXISTS extension_log (
                ts         TIMESTAMPTZ NOT NULL,
                service    TEXT NOT NULL,
                event_type TEXT NOT NULL,
                data       TEXT NOT NULL
            );
        """)

        # §4.3 device_registrations_cache
        conn.execute("""
            CREATE TABLE IF NOT EXISTS device_registrations_cache (
                node_id     TEXT NOT NULL,
                endpoint_id INTEGER NOT NULL,
                label       TEXT NOT NULL DEFAULT '',
                space_id    TEXT NOT NULL DEFAULT '',
                PRIMARY KEY (node_id, endpoint_id)
            );
        """)

        # §4.4 sensor_view — 메트릭 11종 + 뷰 단 정규화 (cluster ID 정정 M1)
        log.info("Re-creating sensor_view")
        conn.execute("DROP VIEW IF EXISTS sensor_view;")
        conn.execute("""
            CREATE VIEW sensor_view AS
            SELECT
                dl.ts,
                dr.space_id,
                dl.node_id,
                dl.endpoint_id,
                CASE dl.cluster_id
                    WHEN 1026 THEN 'temperature'   WHEN 1029 THEN 'humidity'
                    WHEN 1030 THEN 'occupancy'     WHEN 144  THEN 'power_w'
                    WHEN 1037 THEN 'co2'           WHEN 1066 THEN 'pm25'
                    WHEN 1069 THEN 'pm10'          WHEN 1024 THEN 'illuminance'
                    WHEN 6    THEN 'on_off'        WHEN 257  THEN 'lock'
                    WHEN 69   THEN 'contact'
                END AS metric,
                CASE dl.cluster_id
                    WHEN 1026 THEN TRY_CAST(dl.value AS DOUBLE) / 100.0
                    WHEN 1029 THEN TRY_CAST(dl.value AS DOUBLE) / 100.0
                    WHEN 144  THEN TRY_CAST(dl.value AS DOUBLE) / 1000.0
                    WHEN 6    THEN CASE dl.value WHEN 'true' THEN 1.0 WHEN 'false' THEN 0.0 END
                    WHEN 69   THEN CASE dl.value WHEN 'true' THEN 1.0 WHEN 'false' THEN 0.0 END
                    WHEN 1030 THEN CASE dl.value WHEN 'true' THEN 1.0 WHEN 'false' THEN 0.0
                                   ELSE TRY_CAST(dl.value AS DOUBLE) END
                    WHEN 257  THEN CASE TRY_CAST(dl.value AS INTEGER)
                                   WHEN 1 THEN 1.0 WHEN 2 THEN 0.0 END
                    ELSE TRY_CAST(dl.value AS DOUBLE)
                END AS value
            FROM device_state_log dl
            JOIN device_registrations_cache dr
                ON dl.node_id = dr.node_id AND dl.endpoint_id = dr.endpoint_id
            WHERE (dl.cluster_id, dl.attribute) IN (
                (6,'onOff'), (69,'stateValue'), (144,'activePower'), (257,'lockState'),
                (1024,'measuredValue'), (1026,'measuredValue'), (1029,'measuredValue'),
                (1030,'occupancy'), (1037,'measuredValue'), (1066,'measuredValue'), (1069,'measuredValue'));
        """)
        conn.commit()
    finally:
        conn.close()


if __name__ == "__main__":
    from omnihub_shared.logger import configure

    configure()
    init_databases()
