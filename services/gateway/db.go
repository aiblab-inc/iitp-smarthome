package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	_ "modernc.org/sqlite"

	pbGateway "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/gateway"
	pbTypes "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/types"
)

func InitDatabase() (*sql.DB, error) {
	log.Info("Initializing Gateway SQLite database", "path", GlobalConfig.DBPath)

	db, err := sql.Open("sqlite", GlobalConfig.DBPath)
	if err != nil {
		return nil, fmt.Errorf("failed to open database: %w", err)
	}

	// SQLite 단일 writer — Go 풀을 1 커넥션으로 제한해 동시 쓰기를 직렬화(SQLITE_BUSY 제거).
	// 동시 PUT(placement+assign 등)이 WAL write 락 충돌로 실패하던 문제 해결. 또한 PRAGMA(아래)는
	// 커넥션별이라 단일 커넥션이어야 busy_timeout/WAL 이 일관 적용된다. 단일 세대 규모라 직렬화 비용 무시 가능.
	db.SetMaxOpenConns(1)

	_, err = db.Exec("PRAGMA journal_mode=WAL;")
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("failed to set WAL mode: %w", err)
	}

	_, err = db.Exec("PRAGMA busy_timeout=5000;")
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("failed to set busy timeout: %w", err)
	}

	if err := applyMigrations(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("database migrations failed: %w", err)
	}

	log.Info("Gateway database initialized (WAL mode)")
	return db, nil
}

func applyMigrations(db *sql.DB) error {
	_, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version INTEGER PRIMARY KEY,
			applied_at TEXT NOT NULL
		);
	`)
	if err != nil {
		return fmt.Errorf("failed to create schema_migrations table: %w", err)
	}

	migrations := []struct {
		Version int
		Query   string
	}{
		{
			Version: 1,
			Query: `
				CREATE TABLE IF NOT EXISTS spaces (
					id   TEXT PRIMARY KEY,
					name TEXT NOT NULL
				);
			`,
		},
		{
			Version: 2,
			Query: `
				CREATE TABLE IF NOT EXISTS device_registrations (
					node_id  TEXT NOT NULL,
					ep       INTEGER NOT NULL,
					label    TEXT NOT NULL DEFAULT '',
					space_id TEXT NOT NULL DEFAULT '',
					PRIMARY KEY (node_id, ep)
				);
			`,
		},
		{
			Version: 3,
			Query: `
				-- Seed Spaces (spaces)
				INSERT OR IGNORE INTO spaces (id, name) VALUES ('space-living', '거실');
				INSERT OR IGNORE INTO spaces (id, name) VALUES ('space-balcony-front', '거실 베란다');
				INSERT OR IGNORE INTO spaces (id, name) VALUES ('space-room-main', '안방');
				INSERT OR IGNORE INTO spaces (id, name) VALUES ('space-room-sub1', '침실 1');
				INSERT OR IGNORE INTO spaces (id, name) VALUES ('space-room-sub2', '침실 2');
				INSERT OR IGNORE INTO spaces (id, name) VALUES ('space-bath-public', '공용 욕실');
				INSERT OR IGNORE INTO spaces (id, name) VALUES ('space-bath-main', '안방 욕실');
				INSERT OR IGNORE INTO spaces (id, name) VALUES ('space-utility', '뒷베란다');
				INSERT OR IGNORE INTO spaces (id, name) VALUES ('space-pantry', '팬트리');
				INSERT OR IGNORE INTO spaces (id, name) VALUES ('space-alpha', '알파룸');
				INSERT OR IGNORE INTO spaces (id, name) VALUES ('space-kitchen', '주방');
			`,
		},
		{
			// presence 기기 토큰 매핑 (D23-2 G2, db-schema §2.4) — 평문 미보존(해시만).
			Version: 4,
			Query: `
				CREATE TABLE IF NOT EXISTS presence_devices (
					token_hash TEXT PRIMARY KEY,
					user_id    TEXT NOT NULL,
					device_id  TEXT NOT NULL,
					created_at TEXT NOT NULL
				);
			`,
		},
		{
			// 세대 설정(D19 household.address/timezone) — Gateway 소유 durable 정본.
			// state:home:household 재미러(X2)의 출처. kv 단일 테이블.
			Version: 5,
			Query: `
				CREATE TABLE IF NOT EXISTS household (
					k TEXT PRIMARY KEY,
					v TEXT NOT NULL
				);
			`,
		},
		{
			// 온보딩 완료 상태(D19 setup_state) — 확정 Gateway SQLite 4종 중 하나.
			// 단일 행(id=1) setup_completed 플래그. 온보딩 마법사 완료 여부 정본.
			Version: 6,
			Query: `
				CREATE TABLE IF NOT EXISTS setup_state (
					id              INTEGER PRIMARY KEY CHECK (id = 1),
					setup_completed INTEGER NOT NULL DEFAULT 0
				);
				INSERT OR IGNORE INTO setup_state (id, setup_completed) VALUES (1, 0);
			`,
		},
		{
			// device_type 스냅샷(D25 §25.3) — AssignDevice 시 unassigned 카탈로그에서 캡처.
			// Matter Device Type ID(숫자). canon(§25.4)으로 en(LLM)/ko(UI) 조회. cluster_id 공간 아님.
			Version: 7,
			Query: `
				ALTER TABLE device_registrations ADD COLUMN device_type INTEGER NOT NULL DEFAULT 0;
			`,
		},
		{
			// 2-(B), D19 §4 ④: 기본 아파트 템플릿 시드(Version 3) 제거 — 공간은 first-run 마법사가
			// 생성한다(POST /api/spaces). 빈 spaces로 출발해야 #7 setup/status의 `spaces>0` 신호가
			// 유의미해진다(시드가 항상 채우면 vacuous). 불변 마이그레이션 유지를 위해 Version 3은
			// 그대로 두고 여기서 정리한다 — fresh DB는 seed→delete 순삭, 기존 dev DB는 정리.
			// space_id는 FK가 아니라 string이므로 device_registrations 참조는 끊기지 않는다(dangling 무해).
			Version: 8,
			Query: `
				DELETE FROM spaces WHERE id IN (
					'space-living','space-balcony-front','space-room-main','space-room-sub1',
					'space-room-sub2','space-bath-public','space-bath-main','space-utility',
					'space-pantry','space-alpha','space-kitchen'
				);
			`,
		},
		{
			// 갭C: presence_devices에 home_bssids(자가보고 홈 BSSID 집합, JSON 배열) 가산.
			// BSSID 보정은 2026-06-21 G2에서 정본화됐으나(svc-gateway §186-187·db-schema §2.4) Version 4
			// 구현(2026-06-15)에 누락됐던 컬럼을 back-implement. v1 baseline 동결 불변 + Version 7
			// ALTER ADD COLUMN 선례와 동형(가산 마이그레이션). 등록 시 보고된 집합을 저장·in-place upsert.
			Version: 9,
			Query: `
				ALTER TABLE presence_devices ADD COLUMN home_bssids TEXT NOT NULL DEFAULT '[]';
			`,
		},
		{
			// 평면도 JSON 전용(frontend.md §13-6 · 2026-06-29 개정): floorplan = 세대당 1장 단일 원자
			// geometry JSON 문서(CartesianData: canvas·points·walls·doors·rooms[space_id,corners], 좌표 미터),
			// device_placement = 기기 핀 x/y(미터, node 단위). 둘 다 선택적(미설정=그리드 폴백). 구
			// space_geometry/이미지 BLOB 모델은 폐기. v1 baseline 동결 불변 + Version 7·9 ALTER 선례와 동형 가산.
			Version: 10,
			Query: `
				CREATE TABLE IF NOT EXISTS floorplan (
					id         INTEGER PRIMARY KEY CHECK (id = 1),
					data       TEXT    NOT NULL,
					version    INTEGER NOT NULL DEFAULT 1,
					updated_at TEXT    NOT NULL
				);
				CREATE TABLE IF NOT EXISTS device_placement (
					node_id TEXT PRIMARY KEY,
					x       REAL NOT NULL,
					y       REAL NOT NULL
				);
			`,
		},
	}

	for _, m := range migrations {
		var exists int
		err := db.QueryRow("SELECT COUNT(*) FROM schema_migrations WHERE version = ?", m.Version).Scan(&exists)
		if err != nil {
			return fmt.Errorf("failed to check migration version %d: %w", m.Version, err)
		}

		if exists == 0 {
			log.Info("Applying database migration", "version", m.Version)
			tx, err := db.Begin()
			if err != nil {
				return err
			}

			if _, err := tx.Exec(m.Query); err != nil {
				tx.Rollback()
				return fmt.Errorf("failed to execute migration %d: %w", m.Version, err)
			}

			appliedAt := time.Now().Format(time.RFC3339)
			if _, err := tx.Exec("INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)", m.Version, appliedAt); err != nil {
				tx.Rollback()
				return fmt.Errorf("failed to log migration version %d: %w", m.Version, err)
			}

			if err := tx.Commit(); err != nil {
				return err
			}
			log.Info("Migration applied", "version", m.Version)
		}
	}

	return nil
}

// GetHomeProfileSnapshot retrieves the full state of spaces and device registrations to build a pbGateway.HomeProfileResponse
func GetHomeProfileSnapshot(ctx context.Context, db *sql.DB) (*pbGateway.HomeProfileResponse, error) {
	// 1. Fetch spaces
	spaceRows, err := db.QueryContext(ctx, "SELECT id, name FROM spaces")
	if err != nil {
		return nil, fmt.Errorf("failed to query spaces: %w", err)
	}
	defer spaceRows.Close()

	var spaces []*pbTypes.Space
	for spaceRows.Next() {
		var s pbTypes.Space
		if err := spaceRows.Scan(&s.Id, &s.Name); err != nil {
			return nil, fmt.Errorf("failed to scan space: %w", err)
		}
		spaces = append(spaces, &s)
	}
	// rows.Next() 는 EOF 와 에러(컨텍스트 만료·WAL reader timeout 등) 모두에서 false 를
	// 반환하므로, Err() 미확인 시 부분 결과가 success 로 전파돼 불완전 홈프로파일이
	// 시스템 전체로 브로드캐스트된다(TriggerProfileUpdateEvent → PublishProfileUpdated).
	if err := spaceRows.Err(); err != nil {
		return nil, fmt.Errorf("spaces iteration error: %w", err)
	}

	// 2. Fetch device registrations
	deviceRows, err := db.QueryContext(ctx, "SELECT node_id, ep, label, space_id, device_type FROM device_registrations")
	if err != nil {
		return nil, fmt.Errorf("failed to query device registrations: %w", err)
	}
	defer deviceRows.Close()

	var regs []*pbTypes.DeviceRegistration
	for deviceRows.Next() {
		var dr pbTypes.DeviceRegistration
		if err := deviceRows.Scan(&dr.NodeId, &dr.EndpointId, &dr.Label, &dr.SpaceId, &dr.DeviceType); err != nil {
			return nil, fmt.Errorf("failed to scan device registration: %w", err)
		}
		regs = append(regs, &dr)
	}
	if err := deviceRows.Err(); err != nil {
		return nil, fmt.Errorf("device registrations iteration error: %w", err)
	}

	return &pbGateway.HomeProfileResponse{
		Spaces:              spaces,
		DeviceRegistrations: regs,
	}, nil
}

// TriggerProfileUpdateEvent broadcasts the updated home profile to the whole system
func TriggerProfileUpdateEvent(ctx context.Context, db *sql.DB) error {
	snapshot, err := GetHomeProfileSnapshot(ctx, db)
	if err != nil {
		return fmt.Errorf("failed to create snapshot for update: %w", err)
	}

	// Timeout 2s for Redis publish
	pubCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	return GlobalRedis.PublishProfileUpdated(pubCtx, snapshot)
}

// CreateSpaceTx inserts a space to SQLite and mirrors it to Redis with transactional safety
func CreateSpaceTx(ctx context.Context, db *sql.DB, id, name string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to start tx: %w", err)
	}

	_, err = tx.ExecContext(ctx, "INSERT INTO spaces (id, name) VALUES (?, ?)", id, name)
	if err != nil {
		tx.Rollback()
		return fmt.Errorf("sqlite insert space failed: %w", err)
	}

	// Redis mirror before commit — allows atomic rollback on failure
	redisCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := GlobalRedis.HSetSpace(redisCtx, id, name); err != nil {
		tx.Rollback()
		return fmt.Errorf("redis mirror failed, sqlite rolled back: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("sqlite commit failed: %w", err)
	}

	// Trigger async broadcast profile updated
	go func() {
		if err := TriggerProfileUpdateEvent(context.Background(), db); err != nil {
			log.Error("Failed to trigger profile update event after CreateSpace", "err", err)
		}
	}()

	return nil
}

// UpdateSpaceTx updates a space in SQLite and mirrors it to Redis with transactional safety
// ErrSpaceNotFound — UpdateSpaceTx 가 일치하는 space row 가 없을 때 반환(핸들러가 404 매핑).
var ErrSpaceNotFound = errors.New("space not found")

// ErrSpaceHasDevices — DeleteSpaceTx 가 배정 기기가 남은 공간 삭제를 거부할 때 반환(핸들러가 409 매핑).
// G1 가드(frontend.md §13-6 정합성 규약): 등록 기기는 항상 유효 space_id 를 보유해야 한다(agent 위치
// 추론 불변식). 과거 silent unassign(space_id=”)은 agent 위치 미상을 유발하므로 가드로 교체됨.
var ErrSpaceHasDevices = errors.New("space has assigned devices")

func UpdateSpaceTx(ctx context.Context, db *sql.DB, id, name string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to start tx: %w", err)
	}

	res, err := tx.ExecContext(ctx, "UPDATE spaces SET name = ? WHERE id = ?", name, id)
	if err != nil {
		tx.Rollback()
		return fmt.Errorf("sqlite update space failed: %w", err)
	}
	// RowsAffected==0 = 없는 space 에 PUT → 과거엔 commit 성공으로 200 silent no-op 였다. 404 로 구분.
	if n, aerr := res.RowsAffected(); aerr == nil && n == 0 {
		tx.Rollback()
		return ErrSpaceNotFound
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("sqlite commit failed: %w", err)
	}

	redisCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := GlobalRedis.HSetSpace(redisCtx, id, name); err != nil {
		log.Error("Redis mirror HSET failed after commit (UpdateSpace)", "space_id", id, "err", err)
	}

	// Trigger async broadcast profile updated
	go func() {
		if err := TriggerProfileUpdateEvent(context.Background(), db); err != nil {
			log.Error("Failed to trigger profile update event after UpdateSpace", "err", err)
		}
	}()

	return nil
}

// DeleteSpaceTx deletes a space from SQLite and mirrors it to Redis with transactional safety.
// G1 가드(frontend.md §13-6): 배정 기기가 남은 공간은 삭제를 거부(ErrSpaceHasDevices→409)한다.
// 과거의 silent unassign(space_id=”)은 등록 기기를 위치 미상으로 만들어 agent 추론을 깨므로 폐기됨 —
// 세대원이 기기를 다른 공간으로 먼저 재배정해야 한다(불변식: 등록 기기는 항상 유효 space_id 보유).
func DeleteSpaceTx(ctx context.Context, db *sql.DB, id string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to start tx: %w", err)
	}

	// G1 가드: 배정 기기가 있으면 삭제 거부(삭제 전에 검사 → 원자적 거부).
	var deviceCount int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM device_registrations WHERE space_id = ?", id).Scan(&deviceCount); err != nil {
		tx.Rollback()
		return fmt.Errorf("failed to count devices for space: %w", err)
	}
	if deviceCount > 0 {
		tx.Rollback()
		return ErrSpaceHasDevices
	}

	_, err = tx.ExecContext(ctx, "DELETE FROM spaces WHERE id = ?", id)
	if err != nil {
		tx.Rollback()
		return fmt.Errorf("sqlite delete space failed: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("sqlite commit failed: %w", err)
	}

	// Redis mirror is best-effort after commit — divergence healed by TriggerProfileUpdateEvent
	redisCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := GlobalRedis.HDelSpace(redisCtx, id); err != nil {
		log.Error("Redis mirror HDEL failed after commit (DeleteSpace)", "space_id", id, "err", err)
	}

	// Trigger async broadcast profile updated
	go func() {
		if err := TriggerProfileUpdateEvent(context.Background(), db); err != nil {
			log.Error("Failed to trigger profile update event after DeleteSpace", "err", err)
		}
	}()

	return nil
}

// --- 평면도 geometry / 기기 핀 좌표 (frontend.md §13-6, JSON 전용) ---
// floorplan/device_placement 는 프론트 전용 데이터(agent 미소비)라 Redis 미러·profile event 를 두지
// 않는다. TODO(floorplan): §13-6 live-bound(home-profile 스냅샷 인라인 + Redis 투영 + WS 브로드캐스트로
// 타 클라 실시간 전파)는 후속 트랙으로 이연 — 현재는 직접 GET 로드/PUT 저장.

// GetFloorplan 은 세대 geometry JSON 문서를 반환한다(없으면 found=false → 핸들러 404 → 그리드 폴백).
func GetFloorplan(ctx context.Context, db *sql.DB) (data string, version int, found bool, err error) {
	e := db.QueryRowContext(ctx, "SELECT data, version FROM floorplan WHERE id = 1").Scan(&data, &version)
	if errors.Is(e, sql.ErrNoRows) {
		return "", 0, false, nil
	}
	if e != nil {
		return "", 0, false, fmt.Errorf("sqlite select floorplan failed: %w", e)
	}
	return data, version, true, nil
}

// PutFloorplan 은 geometry JSON 문서 전체를 원자 교체하고 version 을 +1 하여 반환한다.
func PutFloorplan(ctx context.Context, db *sql.DB, data string) (int, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("failed to start tx: %w", err)
	}
	var version int
	// 기존 version(없으면 0) → +1. ErrNoRows 는 version=0 유지.
	if e := tx.QueryRowContext(ctx, "SELECT version FROM floorplan WHERE id = 1").Scan(&version); e != nil && !errors.Is(e, sql.ErrNoRows) {
		tx.Rollback()
		return 0, fmt.Errorf("sqlite select floorplan version failed: %w", e)
	}
	version++
	now := time.Now().Format(time.RFC3339)
	_, err = tx.ExecContext(ctx, `
		INSERT INTO floorplan (id, data, version, updated_at) VALUES (1, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET data = excluded.data, version = excluded.version, updated_at = excluded.updated_at`,
		data, version, now)
	if err != nil {
		tx.Rollback()
		return 0, fmt.Errorf("sqlite upsert floorplan failed: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("sqlite commit failed: %w", err)
	}
	return version, nil
}

// DeleteFloorplan 은 세대 geometry 문서를 제거한다(→ 그리드 폴백).
func DeleteFloorplan(ctx context.Context, db *sql.DB) error {
	if _, err := db.ExecContext(ctx, "DELETE FROM floorplan WHERE id = 1"); err != nil {
		return fmt.Errorf("sqlite delete floorplan failed: %w", err)
	}
	return nil
}

// PutPlacement 은 기기(node) 핀 좌표를 upsert 한다(미터).
func PutPlacement(ctx context.Context, db *sql.DB, nodeID string, x, y float64) error {
	if _, err := db.ExecContext(ctx, "REPLACE INTO device_placement (node_id, x, y) VALUES (?, ?, ?)", nodeID, x, y); err != nil {
		return fmt.Errorf("sqlite upsert placement failed: %w", err)
	}
	return nil
}

// DeletePlacement 은 기기(node) 핀을 제거한다.
func DeletePlacement(ctx context.Context, db *sql.DB, nodeID string) error {
	if _, err := db.ExecContext(ctx, "DELETE FROM device_placement WHERE node_id = ?", nodeID); err != nil {
		return fmt.Errorf("sqlite delete placement failed: %w", err)
	}
	return nil
}

// Placement = 기기 핀 좌표(미터, node 단위). GET /api/placements 응답 요소.
type Placement struct {
	NodeID string  `json:"node_id"`
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
}

// GetAllPlacements 는 세대 전체 기기 핀 좌표를 반환한다(없으면 빈 슬라이스 → 그리드 폴백).
// geometry(GetFloorplan)와 분리된 read — placement-scope live-bound 신호 시 핀만 갱신(churn 격리, §13-6).
func GetAllPlacements(ctx context.Context, db *sql.DB) ([]Placement, error) {
	rows, err := db.QueryContext(ctx, "SELECT node_id, x, y FROM device_placement ORDER BY node_id")
	if err != nil {
		return nil, fmt.Errorf("sqlite select placements failed: %w", err)
	}
	defer rows.Close()
	out := []Placement{}
	for rows.Next() {
		var p Placement
		if err := rows.Scan(&p.NodeID, &p.X, &p.Y); err != nil {
			return nil, fmt.Errorf("sqlite scan placement failed: %w", err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("sqlite rows placements failed: %w", err)
	}
	return out, nil
}

// AssignDeviceTx upserts a device registration to SQLite and mirrors it to Redis with transactional safety
func AssignDeviceTx(ctx context.Context, db *sql.DB, nodeID string, ep int32, label, spaceID string) error {
	// D25 §25.3: snapshot the Matter Device Type ID from the Matter-owned unassigned catalog
	// before it is deleted below (HDelUnassignedDevice). On a miss — re-assignment (catalog already
	// consumed) or catalog absent — preserve the existing reg snapshot rather than wiping it to 0.
	deviceType := int32(0)
	{
		lookupCtx, lcancel := context.WithTimeout(ctx, 2*time.Second)
		dt, lerr := GlobalRedis.GetUnassignedDeviceType(lookupCtx, nodeID, ep)
		lcancel()
		if lerr != nil {
			log.Warn("device_type snapshot lookup failed; will preserve existing or degrade to 0", "node_id", nodeID, "ep", ep, "err", lerr)
		}
		deviceType = dt
		if deviceType == 0 {
			var existing int32
			if e := db.QueryRowContext(ctx, "SELECT device_type FROM device_registrations WHERE node_id = ? AND ep = ?", nodeID, ep).Scan(&existing); e == nil && existing != 0 {
				deviceType = existing // re-assignment: keep prior snapshot
			}
		}
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to start tx: %w", err)
	}

	// Use REPLACE INTO for sqlite upsert representation
	_, err = tx.ExecContext(ctx, `
		REPLACE INTO device_registrations (node_id, ep, label, space_id, device_type)
		VALUES (?, ?, ?, ?, ?)`, nodeID, ep, label, spaceID, deviceType)
	if err != nil {
		tx.Rollback()
		return fmt.Errorf("sqlite replace device failed: %w", err)
	}

	// Redis mirror before commit — allows atomic rollback on failure
	redisCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := GlobalRedis.HSetDeviceReg(redisCtx, nodeID, ep, label, spaceID, deviceType); err != nil {
		tx.Rollback()
		return fmt.Errorf("redis mirror failed, sqlite rolled back: %w", err)
	}
	_ = GlobalRedis.HDelUnassignedDevice(redisCtx, nodeID)

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("sqlite commit failed: %w", err)
	}

	// Trigger async broadcast profile updated
	go func() {
		if err := TriggerProfileUpdateEvent(context.Background(), db); err != nil {
			log.Error("Failed to trigger profile update event after AssignDevice", "err", err)
		}
	}()

	return nil
}

// DeleteDeviceTx removes a device from SQLite and mirrors it to Redis with transactional safety
func DeleteDeviceTx(ctx context.Context, db *sql.DB, nodeID string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to start tx: %w", err)
	}

	// Find endpoints first for Redis mirror cleanups
	rows, err := tx.QueryContext(ctx, "SELECT ep FROM device_registrations WHERE node_id = ?", nodeID)
	var endpoints []int32
	if err == nil {
		for rows.Next() {
			var ep int32
			if err := rows.Scan(&ep); err == nil {
				endpoints = append(endpoints, ep)
			}
		}
		rows.Close()
	}

	// SQLite Delete
	_, err = tx.ExecContext(ctx, "DELETE FROM device_registrations WHERE node_id = ?", nodeID)
	if err != nil {
		tx.Rollback()
		return fmt.Errorf("sqlite delete device failed: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("sqlite commit failed: %w", err)
	}

	// Redis mirrors are best-effort after commit — divergence healed by TriggerProfileUpdateEvent
	redisCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	for _, ep := range endpoints {
		if err := GlobalRedis.HDelDeviceReg(redisCtx, nodeID, ep); err != nil {
			log.Error("Redis mirror HDEL failed after commit (DeleteDevice)", "node_id", nodeID, "ep", ep, "err", err)
		}
	}
	_ = GlobalRedis.HDelUnassignedDevice(redisCtx, nodeID)

	// Trigger async broadcast profile updated
	go func() {
		if err := TriggerProfileUpdateEvent(context.Background(), db); err != nil {
			log.Error("Failed to trigger profile update event after DeleteDevice", "err", err)
		}
	}()

	return nil
}
