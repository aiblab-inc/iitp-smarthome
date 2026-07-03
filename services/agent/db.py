import json
import os
import sqlite3
import time
from datetime import datetime, timedelta, timezone

import duckdb

from omnihub_shared.logger import get_logger
from omnihub_shared.proto import agent_pb2

log = get_logger("agent")

SQLITE_DB_PATH = "/tmp/omnihub/agent.db"
DUCKDB_PATH = "/tmp/omnihub/agent.duckdb"

# 데이터 보존 기간 (일)
RETENTION_CHECKPOINTS_DAYS   = 365
RETENTION_DEVICE_LOG_DAYS    = 365
RETENTION_EXEC_HISTORY_DAYS  = 180
RETENTION_EXTENSION_LOG_DAYS = 180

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


def _insert_extension_log(svc_name: str, event_type: str, data_str: str) -> None:
    """extension_log DuckDB 단건 INSERT (append-only, asyncio.to_thread 대상)."""
    conn = duckdb.connect(DUCKDB_PATH)
    try:
        conn.execute(
            "INSERT INTO extension_log (ts, service, event_type, data) VALUES (now(), ?, ?, ?);",
            (svc_name, event_type, data_str),
        )
    finally:
        conn.close()


def _sync_load_analysis_inputs(now: datetime) -> tuple:
    """run_periodic_analysis용 DB 조회를 동기 함수로 분리 (asyncio.to_thread 대상)."""
    conn = connect_sqlite()
    try:
        cur = conn.cursor()
        cur.execute("SELECT name, trigger_events, action FROM automation_rules WHERE enabled = 1;")
        existing_rules = [{"name": r[0], "trigger_events": r[1], "action": r[2]} for r in cur.fetchall()]
        cur.execute(
            "SELECT suggestion_text FROM pending_suggestions WHERE status = 'pending' AND expires_at > ?;",
            (now.isoformat(),)
        )
        pending_texts = [{"suggestion_text": r[0]} for r in cur.fetchall()]
        cur.execute(
            """SELECT ar.name, ar.action, COUNT(eh.id) AS exec_count
               FROM execution_history eh
               JOIN automation_rules ar ON eh.rule_id = ar.id
               WHERE eh.executed_at > ?
               GROUP BY eh.rule_id ORDER BY exec_count DESC LIMIT 20;""",
            ((now - timedelta(days=30)).isoformat(),)
        )
        execution_summary = [{"name": r[0], "action": r[1], "exec_count": r[2]} for r in cur.fetchall()]
    finally:
        conn.close()

    extension_log_summary = []
    try:
        _dconn = duckdb.connect(DUCKDB_PATH)
        _rows = _dconn.execute("""
            SELECT service, event_type, COUNT(*) AS event_count, MAX(ts)::TEXT AS last_seen
            FROM extension_log
            WHERE ts > now() - INTERVAL '30 days'
            GROUP BY service, event_type ORDER BY event_count DESC LIMIT 20;
        """).fetchall()
        _dconn.close()
        extension_log_summary = [
            {"service": r[0], "event_type": r[1], "event_count": r[2], "last_seen": r[3]}
            for r in _rows
        ]
    except Exception as e:
        log.warning("Failed to load extension_log summary for analysis", err=str(e))

    return existing_rules, pending_texts, execution_summary, extension_log_summary


def _sync_upsert_thread_registry(thread_id: str, last_active_at: str) -> None:
    conn = connect_sqlite()
    try:
        conn.execute(
            "INSERT OR REPLACE INTO thread_registry (thread_id, last_active_at) VALUES (?, ?);",
            (thread_id, last_active_at)
        )
        conn.commit()
    finally:
        conn.close()


def _sync_load_pending_suggestions(now_iso: str) -> list:
    """미해결 자동화 제안 (id, suggestion_text) — 인라인 SuggestionCard(frontend.md §11-6 ④ B1) done 동봉용."""
    conn = connect_sqlite()
    try:
        cur = conn.cursor()
        cur.execute(
            "SELECT id, suggestion_text FROM pending_suggestions "
            "WHERE status = 'pending' AND expires_at > ? ORDER BY created_at;",
            (now_iso,)
        )
        return [(str(r[0]), r[1]) for r in cur.fetchall()]
    finally:
        conn.close()


# ---------------------------------------------------------------------------
# SQLite sync helpers (B7~B16) — asyncio.to_thread 에서 호출. 순수 DB I/O만 담는다.
# ---------------------------------------------------------------------------

def _db_scheduled_rules():
    """B7: 활성 자동화 룰 (id, trigger_events) 전체 반환. 필터링은 호출자(핸들러) 담당."""
    conn = connect_sqlite()
    cur = conn.cursor()
    cur.execute("SELECT id, trigger_events FROM automation_rules WHERE enabled = 1;")
    rows = cur.fetchall()
    conn.close()
    return rows


# 전체 컬럼(메시지 직렬화 정본 — List/Create/Toggle/Update 공통). 순서 = _rule_row_to_msg 와 1:1.
_RULE_MSG_COLS = (
    "id, name, trigger_events, action, enabled, source, created_at, updated_at, "
    "action_type, severity, audience, dedup_field, dedup_window, template, seed_key, "
    "created_by, updated_by"
)


def _rule_row_to_msg(row):
    """_RULE_MSG_COLS 순서 row → AutomationRuleMsg(None→"" / dedup_window None→0)."""
    return agent_pb2.AutomationRuleMsg(
        rule_id=row[0], name=row[1], trigger_events=row[2], action=row[3] or "",
        enabled=bool(row[4]), source=row[5], created_at=row[6], updated_at=row[7],
        action_type=row[8] or "control", severity=row[9] or "", audience=row[10] or "",
        dedup_field=row[11] or "", dedup_window=row[12] or 0, template=row[13] or "",
        seed_key=row[14] or "", created_by=row[15] or "", updated_by=row[16] or "")


def _db_list_rules():
    """B8: 자동화 룰 전체 목록 반환(전체 컬럼)."""
    conn = connect_sqlite()
    cur = conn.cursor()
    cur.execute(f"SELECT {_RULE_MSG_COLS} FROM automation_rules ORDER BY created_at DESC;")
    rows = cur.fetchall()
    conn.close()
    return rows


def _db_get_rule(rule_id):
    """단일 룰 전체 컬럼 SELECT(없으면 None) — Create 직후 메시지 구성용."""
    conn = connect_sqlite()
    row = conn.execute(
        f"SELECT {_RULE_MSG_COLS} FROM automation_rules WHERE id = ?;", (rule_id,)
    ).fetchone()
    conn.close()
    return row


def _db_toggle_rule(enabled, now, rule_id, updated_by=None):
    """B10: enabled 업데이트(+updated_by 스탬프) + commit + SELECT(전체 컬럼). 룰 부재 시 None 반환.
    updated_by: 폼 경로 actor user_id(빈 값/None=미상 → updated_by 갱신 생략, 기존 보존)."""
    conn = connect_sqlite()
    if updated_by:
        conn.execute(
            "UPDATE automation_rules SET enabled = ?, updated_at = ?, updated_by = ? WHERE id = ?;",
            (1 if enabled else 0, now, updated_by, rule_id))
    else:
        conn.execute(
            "UPDATE automation_rules SET enabled = ?, updated_at = ? WHERE id = ?;",
            (1 if enabled else 0, now, rule_id))
    conn.commit()
    row = conn.execute(
        f"SELECT {_RULE_MSG_COLS} FROM automation_rules WHERE id = ?;", (rule_id,)
    ).fetchone()
    conn.close()
    return row  # None 이면 핸들러가 NOT_FOUND abort


def _db_update_rule(sets, params, rule_id):
    """B11: 동적 UPDATE + commit + SELECT. (changed, row) 반환. row=None 또는 changed=0 이면 NOT_FOUND."""
    conn = connect_sqlite()
    cur = conn.execute(f"UPDATE automation_rules SET {', '.join(sets)} WHERE id = ?;", params)
    conn.commit()
    changed = cur.rowcount
    row = conn.execute(
        f"SELECT {_RULE_MSG_COLS} FROM automation_rules WHERE id = ?;", (rule_id,)
    ).fetchone()
    conn.close()
    return changed, row


def _db_delete_rule(rule_id):
    """B12: 자동화 룰 DELETE + commit."""
    conn = connect_sqlite()
    conn.execute("DELETE FROM automation_rules WHERE id = ?;", (rule_id,))
    conn.commit()
    conn.close()


def _db_pending_suggestions(now_iso):
    """B13: 만료되지 않은 pending 제안 목록 반환."""
    conn = connect_sqlite()
    cur = conn.cursor()
    cur.execute(
        "SELECT id, pattern_json, suggestion_text, created_at, expires_at "
        "FROM pending_suggestions WHERE status = 'pending' AND expires_at > ? "
        "ORDER BY created_at DESC;",
        (now_iso,)
    )
    rows = cur.fetchall()
    conn.close()
    return rows


def _db_approve_suggestion(sug_id, rule_id, now):
    """B14: 제안 승인 — SELECT + INSERT automation_rules + UPDATE status, 단일 트랜잭션.
    제안 미존재 시 None 반환(핸들러가 NOT_FOUND abort). 성공 시 True 반환."""
    conn = connect_sqlite()
    cur = conn.cursor()
    cur.execute(
        "SELECT pattern_json, suggestion_text FROM pending_suggestions "
        "WHERE id = ? AND status = 'pending';",
        (sug_id,)
    )
    row = cur.fetchone()
    if not row:
        conn.close()
        return None  # 핸들러가 NOT_FOUND abort
    pattern = json.loads(row[0])
    trigger_events = json.dumps(
        [{"type": "description", "description": pattern.get("trigger", "")}],
        ensure_ascii=False
    )
    action = pattern.get("action", row[1])
    conn.execute(
        "INSERT INTO automation_rules (id, name, trigger_events, action, enabled, source, created_at, updated_at) "
        "VALUES (?, ?, ?, ?, 1, 'suggestion', ?, ?);",
        (rule_id, row[1], trigger_events, action, now, now)
    )
    conn.execute(
        "UPDATE pending_suggestions SET status = 'approved' WHERE id = ?;",
        (sug_id,)
    )
    conn.commit()
    conn.close()
    return True


def _db_reject_suggestion(sug_id):
    """B15: 제안 status = 'rejected' 업데이트 + commit."""
    conn = connect_sqlite()
    conn.execute(
        "UPDATE pending_suggestions SET status = 'rejected' WHERE id = ?;",
        (sug_id,)
    )
    conn.commit()
    conn.close()


def _db_record_dead_letter(dl_id, stream_id, target_user_id, message, severity,
                            delivery_count, reason, correlation_id, failed_at):
    """B16: notification_dead_letter INSERT + commit."""
    conn = connect_sqlite()
    conn.execute(
        "INSERT INTO notification_dead_letter "
        "(id, stream_id, target_user_id, message, severity, delivery_count, reason, correlation_id, failed_at) "
        "VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?);",
        (dl_id, stream_id, target_user_id, message, severity, delivery_count, reason, correlation_id, failed_at),
    )
    conn.commit()
    conn.close()


def _cleanup_sqlite(now: datetime) -> None:
    """startup_cleanup의 SQLite DELETE 블록 — asyncio.to_thread 대상.
    busy_timeout은 connect_sqlite()가 보장(SQLITE_BUSY 흡수)."""
    # 1. pending_suggestions: 만료·거절된 제안 삭제
    try:
        conn = connect_sqlite()
        conn.execute(
            "DELETE FROM pending_suggestions WHERE expires_at < ? OR status = 'rejected';",
            (now.isoformat(),)
        )
        conn.commit()
        conn.close()
        log.info("Cleaned up expired and rejected pending suggestions")
    except Exception as e:
        log.warning("Failed to clean up pending suggestions", err=str(e))

    # 2. execution_history: 6개월 초과 실행 이력 제거
    try:
        conn = connect_sqlite()
        conn.execute(
            "DELETE FROM execution_history WHERE executed_at < ?;",
            ((now - timedelta(days=RETENTION_EXEC_HISTORY_DAYS)).isoformat(),)
        )
        conn.commit()
        conn.close()
        log.info("Cleaned up expired execution history")
    except Exception as e:
        log.warning("Failed to clean up execution history", err=str(e))

    # 3. LangGraph checkpoints: 1년 미활동 thread_id 삭제 (thread_registry 기반)
    try:
        cutoff = (now - timedelta(days=RETENTION_CHECKPOINTS_DAYS)).isoformat()
        conn = connect_sqlite()
        conn.execute("""
            DELETE FROM checkpoints
            WHERE thread_id IN (
                SELECT thread_id FROM thread_registry WHERE last_active_at < ?
            );
        """, (cutoff,))
        deleted_checkpoints = conn.execute("SELECT changes()").fetchone()[0]
        conn.execute("""
            DELETE FROM writes
            WHERE checkpoint_id NOT IN (
                SELECT checkpoint_id FROM checkpoints
            );
        """)
        deleted_writes = conn.execute("SELECT changes()").fetchone()[0]
        conn.execute("DELETE FROM thread_registry WHERE last_active_at < ?;", (cutoff,))
        conn.commit()
        conn.close()
        log.info("Cleaned up LangGraph checkpoints", deleted_checkpoints=deleted_checkpoints, deleted_writes=deleted_writes)
    except Exception as e:
        log.warning("Failed to clean up LangGraph checkpoints", err=str(e))


def _cleanup_duckdb(now: datetime) -> None:
    """startup_cleanup의 DuckDB DELETE 블록 — db.duckdb_mutate 경유(재시도 보호) 대상.
    TransactionException은 re-raise → duckdb_mutate 재시도 루프가 흡수.
    broad except는 로그 후 계속(비치명적 cleanup 실패)."""
    # 1. device_state_log: 1년 초과 레코드 제거
    try:
        conn = duckdb.connect(DUCKDB_PATH)
        try:
            conn.execute(f"DELETE FROM device_state_log WHERE ts < now() - INTERVAL '{RETENTION_DEVICE_LOG_DAYS}' DAY;")
            conn.commit()
        finally:
            conn.close()
        log.info("Cleaned up expired DuckDB device state logs")
    except duckdb.TransactionException:
        raise   # duckdb_mutate가 재시도
    except Exception as e:
        log.warning("Failed to clean up DuckDB device state logs", err=str(e))

    # 2. extension_log: 6개월 초과 레코드 제거
    try:
        conn = duckdb.connect(DUCKDB_PATH)
        try:
            conn.execute(f"DELETE FROM extension_log WHERE ts < now() - INTERVAL '{RETENTION_EXTENSION_LOG_DAYS}' DAY;")
            conn.commit()
        finally:
            conn.close()
        log.info("Cleaned up expired DuckDB extension logs")
    except duckdb.TransactionException:
        raise   # duckdb_mutate가 재시도
    except Exception as e:
        log.warning("Failed to clean up DuckDB extension logs", err=str(e))


def _db_insert_suggestions(rows: list) -> None:
    """pending_suggestions 일괄 INSERT — asyncio.to_thread 대상.
    rows: list of (id, created_at, pattern_json_str, suggestion_text, expires_at)"""
    conn = connect_sqlite()
    try:
        for row in rows:
            conn.execute(
                "INSERT INTO pending_suggestions "
                "(id, created_at, pattern_json, suggestion_text, status, expires_at) "
                "VALUES (?, ?, ?, ?, 'pending', ?);",
                row
            )
        conn.commit()
    finally:
        conn.close()


if __name__ == "__main__":
    from omnihub_shared.logger import configure

    configure()
    init_databases()
