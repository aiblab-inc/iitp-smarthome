package main

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	_ "modernc.org/sqlite"
)

// Store — supervisor.db (확장 단일 정본 + 서명키). DDL 정본 = db-schema.md §8.
// 카탈로그·사용자 env·desired·라이프사이클·Ed25519 서명키를 durable 저장한다.
type Store struct {
	db *sql.DB
}

// ErrNotFound — 미지 확장 name (gRPC NOT_FOUND 매핑).
var ErrNotFound = errors.New("extension not found")

// Extension — extensions 테이블 행(db-schema §8).
type Extension struct {
	Name           string
	Version        string
	ImageURL       string
	Description    string
	EnvSchema      string // JSON: 입력 env 정의(키·필수/선택·표시명)
	VolumeSpec     string // JSON: 필요 볼륨 선언(Supervisor 관리, nullable)
	ResourceLimits string // JSON: CPU/mem 한도(nullable)
	Manifest       string // JSON: tools/context/events 정적 manifest
	EnvJSON        string // JSON: 사용자 입력 env 값(nullable)
	ConfigVersion  int64
	Desired        string // 'enabled' | 'disabled'
	State          string // cataloged|provisioned|validated|validation_failed|enabled|running|failed
	ValidationMsg  string
	UpdatedAt      string // ISO 8601
}

// SigningKey — signing_keys 테이블 행(Ed25519, db-schema §8). private 은 밖으로 안 나간다.
type SigningKey struct {
	Kid        string
	PrivateKey []byte
	PublicKey  []byte
	IsCurrent  bool
	CreatedAt  string
}

func nowISO() string { return time.Now().UTC().Format(time.RFC3339) }

// OpenStore 는 supervisor.db 를 열고(WAL·busy_timeout·foreign_keys) 마이그레이션을 적용한다.
func OpenStore(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open supervisor.db: %w", err)
	}
	for _, pragma := range []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA busy_timeout=5000;",
		"PRAGMA foreign_keys=ON;",
	} {
		if _, err := db.Exec(pragma); err != nil {
			db.Close()
			return nil, fmt.Errorf("pragma %q: %w", pragma, err)
		}
	}
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

// migrate — db-schema §8 스키마 1:1.
func (s *Store) migrate() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS extensions (
  name            TEXT PRIMARY KEY,
  version         TEXT NOT NULL,
  image_url       TEXT NOT NULL,
  description     TEXT,
  env_schema      TEXT NOT NULL,
  volume_spec     TEXT,
  resource_limits TEXT,
  manifest        TEXT NOT NULL,
  env_json        TEXT,
  config_version  INTEGER NOT NULL DEFAULT 0,
  desired         TEXT NOT NULL DEFAULT 'disabled',
  state           TEXT NOT NULL DEFAULT 'cataloged',
  validation_msg  TEXT,
  updated_at      TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS signing_keys (
  kid          TEXT PRIMARY KEY,
  private_key  BLOB NOT NULL,
  public_key   BLOB NOT NULL,
  is_current   INTEGER NOT NULL DEFAULT 0,
  created_at   TEXT NOT NULL
);
`)
	return err
}

// ── extensions ────────────────────────────────────────────────────────────

// InsertCatalog 는 검증 통과한 카탈로그 엔트리를 state='cataloged'·desired='disabled' 로 적재한다.
// name 충돌 시 sqlite UNIQUE 위반 에러를 반환(호출부가 ALREADY_EXISTS 매핑).
func (s *Store) InsertCatalog(e Extension) error {
	_, err := s.db.Exec(`
INSERT INTO extensions
  (name, version, image_url, description, env_schema, volume_spec, resource_limits,
   manifest, config_version, desired, state, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0, 'disabled', 'cataloged', ?)`,
		e.Name, e.Version, e.ImageURL, nullStr(e.Description), e.EnvSchema,
		nullStr(e.VolumeSpec), nullStr(e.ResourceLimits), e.Manifest, nowISO())
	return err
}

// Get 은 name 으로 확장 1행을 읽는다(없으면 ErrNotFound).
func (s *Store) Get(name string) (*Extension, error) {
	row := s.db.QueryRow(`
SELECT name, version, image_url, COALESCE(description,''), env_schema,
       COALESCE(volume_spec,''), COALESCE(resource_limits,''), manifest,
       COALESCE(env_json,''), config_version, desired, state,
       COALESCE(validation_msg,''), updated_at
FROM extensions WHERE name = ?`, name)
	var e Extension
	err := row.Scan(&e.Name, &e.Version, &e.ImageURL, &e.Description, &e.EnvSchema,
		&e.VolumeSpec, &e.ResourceLimits, &e.Manifest, &e.EnvJSON, &e.ConfigVersion,
		&e.Desired, &e.State, &e.ValidationMsg, &e.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}

// List 는 전 확장을 읽는다(reconcile·sys:extensions 재미러용).
func (s *Store) List() ([]Extension, error) {
	rows, err := s.db.Query(`
SELECT name, version, image_url, COALESCE(description,''), env_schema,
       COALESCE(volume_spec,''), COALESCE(resource_limits,''), manifest,
       COALESCE(env_json,''), config_version, desired, state,
       COALESCE(validation_msg,''), updated_at
FROM extensions ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Extension
	for rows.Next() {
		var e Extension
		if err := rows.Scan(&e.Name, &e.Version, &e.ImageURL, &e.Description, &e.EnvSchema,
			&e.VolumeSpec, &e.ResourceLimits, &e.Manifest, &e.EnvJSON, &e.ConfigVersion,
			&e.Desired, &e.State, &e.ValidationMsg, &e.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// SaveProvision 은 env 전체 셋 저장 + config_version++ + 검증 결과 상태를 원자적으로 기록한다.
// state = 'validated' | 'validation_failed'(+msg). 반환값은 갱신된 config_version.
func (s *Store) SaveProvision(name, envJSON, state, validationMsg string) (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	res, err := tx.Exec(`
UPDATE extensions
SET env_json = ?, config_version = config_version + 1,
    state = ?, validation_msg = ?, updated_at = ?
WHERE name = ?`, envJSON, state, nullStr(validationMsg), nowISO(), name)
	if err != nil {
		return 0, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return 0, ErrNotFound
	}

	var cv int64
	if err := tx.QueryRow(`SELECT config_version FROM extensions WHERE name = ?`, name).Scan(&cv); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return cv, nil
}

// SetDesired 는 desired(enabled|disabled)를 갱신한다(Enable/Disable).
func (s *Store) SetDesired(name, desired string) error {
	return s.exec1(`UPDATE extensions SET desired = ?, updated_at = ? WHERE name = ?`,
		desired, nowISO(), name)
}

// SetState 는 라이프사이클 state 를 갱신한다(reconcile·기동 결과 반영).
func (s *Store) SetState(name, state string) error {
	return s.exec1(`UPDATE extensions SET state = ?, updated_at = ? WHERE name = ?`,
		state, nowISO(), name)
}

// Delete 는 행을 영구 삭제한다(Remove = deprovision).
func (s *Store) Delete(name string) error {
	return s.exec1(`DELETE FROM extensions WHERE name = ?`, name)
}

// exec1 은 정확히 1행 영향을 기대하는 UPDATE/DELETE 헬퍼(0행=ErrNotFound).
func (s *Store) exec1(query string, args ...any) error {
	res, err := s.db.Exec(query, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ── signing_keys ──────────────────────────────────────────────────────────

// CurrentSigningKey 는 현행 발급키(is_current=1)를 반환한다(없으면 ErrNotFound → 최초 기동 자가생성 트리거).
func (s *Store) CurrentSigningKey() (*SigningKey, error) {
	row := s.db.QueryRow(`
SELECT kid, private_key, public_key, is_current, created_at
FROM signing_keys WHERE is_current = 1 LIMIT 1`)
	var k SigningKey
	err := row.Scan(&k.Kid, &k.PrivateKey, &k.PublicKey, &k.IsCurrent, &k.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &k, nil
}

// InsertCurrentKey 는 신규 키를 is_current=1 로 삽입하고 직전 현행키들을 0 으로 내린다(회전 — 직전 키는 검증 유예 위해 잔존).
func (s *Store) InsertCurrentKey(k SigningKey) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE signing_keys SET is_current = 0 WHERE is_current = 1`); err != nil {
		return err
	}
	if _, err := tx.Exec(`
INSERT INTO signing_keys (kid, private_key, public_key, is_current, created_at)
VALUES (?, ?, ?, 1, ?)`, k.Kid, k.PrivateKey, k.PublicKey, nowISO()); err != nil {
		return err
	}
	return tx.Commit()
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}
