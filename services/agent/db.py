import os
import sqlite3
import duckdb
from datetime import datetime

SQLITE_DB_PATH = "/tmp/omnihub/agent.db"
DUCKDB_PATH = "/tmp/omnihub/agent.duckdb"

def init_databases():
    print("Initializing Agent Databases...")
    os.makedirs(os.path.dirname(SQLITE_DB_PATH), exist_ok=True)

    # 1. Initialize SQLite (agent.db)
    init_sqlite()

    # 2. Initialize DuckDB (agent.duckdb)
    init_duckdb()
    
    print("Agent databases initialized successfully.")

def init_sqlite():
    print(f"Connecting to SQLite: {SQLITE_DB_PATH}")
    conn = sqlite3.connect(SQLITE_DB_PATH)
    try:
        # Force WAL Mode and Busy Timeout for concurrency
        conn.execute("PRAGMA journal_mode=WAL;")
        conn.execute("PRAGMA busy_timeout=5000;")
        
        # Create schema migration tracker
        conn.execute("""
            CREATE TABLE IF NOT EXISTS schema_migrations (
                version INTEGER PRIMARY KEY,
                applied_at TEXT NOT NULL
            );
        """)
        conn.commit()

        # Define sequential migrations
        migrations = [
            (1, """
                CREATE TABLE IF NOT EXISTS automation_rules (
                    id             TEXT PRIMARY KEY,
                    name           TEXT NOT NULL,
                    trigger_events TEXT NOT NULL,
                    action         TEXT NOT NULL,
                    enabled        INTEGER NOT NULL DEFAULT 1,
                    source         TEXT NOT NULL DEFAULT 'user',
                    created_at     TEXT NOT NULL,
                    updated_at     TEXT NOT NULL
                );
            """),
            (2, """
                CREATE TABLE IF NOT EXISTS execution_history (
                    id           TEXT PRIMARY KEY,
                    rule_id      TEXT NOT NULL REFERENCES automation_rules(id),
                    triggered_by TEXT NOT NULL,
                    executed_at  TEXT NOT NULL,
                    result       TEXT NOT NULL
                );
            """),
            (4, """
                CREATE TABLE IF NOT EXISTS pending_suggestions (
                    id              TEXT PRIMARY KEY,
                    created_at      TEXT NOT NULL,
                    pattern_json    TEXT NOT NULL,
                    suggestion_text TEXT NOT NULL,
                    status          TEXT NOT NULL DEFAULT 'pending',
                    expires_at      TEXT NOT NULL
                );
            """),
            (5, """
                CREATE TABLE IF NOT EXISTS thread_registry (
                    thread_id      TEXT PRIMARY KEY,
                    last_active_at TEXT NOT NULL
                );
            """)
        ]

        for version, query in migrations:
            cursor = conn.cursor()
            cursor.execute("SELECT COUNT(*) FROM schema_migrations WHERE version = ?", (version,))
            exists = cursor.fetchone()[0]
            
            if not exists:
                print(f"Applying SQLite migration version {version}...")
                try:
                    conn.execute(query)
                    conn.execute(
                        "INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)",
                        (version, datetime.utcnow().isoformat())
                    )
                    conn.commit()
                    print(f"Successfully applied SQLite migration version {version}")
                except Exception as e:
                    conn.rollback()
                    raise RuntimeError(f"Failed SQLite migration version {version}: {e}")
    finally:
        conn.close()

def init_duckdb():
    print(f"Connecting to DuckDB: {DUCKDB_PATH}")
    # Connection to DuckDB creates the file if not exists
    conn = duckdb.connect(DUCKDB_PATH)
    try:
        # Create core tables
        print("Creating DuckDB tables if not exist...")
        
        # 1. device_state_log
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

        # 2. extension_log
        conn.execute("""
            CREATE TABLE IF NOT EXISTS extension_log (
                ts         TIMESTAMPTZ NOT NULL,
                service    TEXT NOT NULL,
                event_type TEXT NOT NULL,
                data       TEXT NOT NULL
            );
        """)

        # 3. device_registrations_cache
        conn.execute("""
            CREATE TABLE IF NOT EXISTS device_registrations_cache (
                node_id     TEXT NOT NULL,
                endpoint_id INTEGER NOT NULL,
                label       TEXT NOT NULL DEFAULT '',
                space_id    TEXT NOT NULL DEFAULT '',
                PRIMARY KEY (node_id, endpoint_id)
            );
        """)

        # 4. Create virtual view (sensor_view)
        print("Re-creating sensor_view in DuckDB...")
        # Views are virtual, so we can safely DROP and RE-CREATE
        conn.execute("DROP VIEW IF EXISTS sensor_view;")
        conn.execute("""
            CREATE VIEW sensor_view AS
            SELECT
                dl.ts,
                dr.space_id,
                CASE dl.cluster_id
                    WHEN 1024  THEN 'occupancy'
                    WHEN 1026  THEN 'temperature'
                    WHEN 1029  THEN 'humidity'
                    WHEN 1030  THEN 'illuminance'
                    WHEN 1067  THEN 'co2'
                    WHEN 681   THEN 'pm25'
                    WHEN 682   THEN 'pm10'
                    WHEN 64636 THEN 'air_quality'
                    WHEN 144   THEN 'power'
                END AS metric,
                TRY_CAST(dl.value AS DOUBLE) AS value
            FROM device_state_log dl
            JOIN device_registrations_cache dr
                ON dl.node_id = dr.node_id AND dl.endpoint_id = dr.endpoint_id
            WHERE dl.cluster_id IN (1024, 1026, 1029, 1030, 1067, 681, 682, 64636, 144);
        """)
        conn.commit()
    finally:
        conn.close()

if __name__ == "__main__":
    init_databases()
