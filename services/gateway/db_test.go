package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// TestInitDatabaseAndMigrations verifies that DB initialization is idempotent
// and creates all required tables with correct schemas.
func TestInitDatabaseAndMigrations(t *testing.T) {
	// Create isolated temp dir for database testing
	tempDir, err := os.MkdirTemp("", "omnihub_db_test_*")
	if err != nil {
		t.Fatalf("failed to create temp directory: %v", err)
	}
	defer os.RemoveAll(tempDir)

	// Mock config
	GlobalConfig = &Config{
		DBPath: filepath.Join(tempDir, "gateway_test.db"),
	}

	// 1. First initialization (creates tables)
	db, err := InitDatabase()
	if err != nil {
		t.Fatalf("first InitDatabase failed: %v", err)
	}
	
	// Verify WAL mode setting
	var journalMode string
	err = db.QueryRow("PRAGMA journal_mode;").Scan(&journalMode)
	if err != nil {
		t.Errorf("failed to check journal mode: %v", err)
	}
	if journalMode != "wal" {
		t.Errorf("expected journal mode wal, got %s", journalMode)
	}

	// Verify table structures exist
	var exists int
	err = db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='spaces'").Scan(&exists)
	if err != nil || exists != 1 {
		t.Errorf("spaces table was not created")
	}

	err = db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='device_registrations'").Scan(&exists)
	if err != nil || exists != 1 {
		t.Errorf("device_registrations table was not created")
	}
	db.Close()

	// 2. Second initialization (idempotency milestone - should pass with zero errors)
	db2, err := InitDatabase()
	if err != nil {
		t.Fatalf("second InitDatabase (idempotency check) failed: %v", err)
	}
	db2.Close()
}

// TestTransactionRollbackOnRedisFailure verifies the 'Atomic Integrity Safeguard':
// If SQLite insert succeeds but Redis mirroring fails, the SQLite transaction MUST rollback.
func TestTransactionRollbackOnRedisFailure(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "omnihub_rollback_test_*")
	if err != nil {
		t.Fatalf("failed to create temp directory: %v", err)
	}
	defer os.RemoveAll(tempDir)

	GlobalConfig = &Config{
		DBPath: filepath.Join(tempDir, "gateway_test.db"),
	}

	db, err := InitDatabase()
	if err != nil {
		t.Fatalf("failed to init database: %v", err)
	}
	defer db.Close()

	// Force GlobalRedis to be nil or misconfigured to guarantee a Redis operation failure
	GlobalRedis = &RedisService{client: nil} // Will trigger panic/nil pointer dereference or error inside go-redis, which returns error

	ctx := context.Background()
	testSpaceID := "space-test-001"
	testSpaceName := "테스트 안방"

	// Executing CreateSpaceTx. This should fail due to Redis HSET error and trigger transaction rollback.
	err = CreateSpaceTx(ctx, db, testSpaceID, testSpaceName)
	if err == nil {
		t.Fatalf("expected CreateSpaceTx to fail due to Redis offline, but it returned no error")
	}
	t.Logf("CreateSpaceTx failed as expected with message: %v", err)

	// Verify that SQLite space was rolled back and DOES NOT exist in database
	var count int
	err = db.QueryRow("SELECT COUNT(*) FROM spaces WHERE id = ?", testSpaceID).Scan(&count)
	if err != nil {
		t.Fatalf("failed to query spaces table: %v", err)
	}

	if count != 0 {
		t.Errorf("Atomic integrity violated! Space '%s' was stored in SQLite despite Redis mirroring failure", testSpaceID)
	} else {
		t.Log("Atomic integrity preserved: SQLite transaction successfully rolled back upon Redis failure.")
	}
}

// TestDeviceAssignmentRollbackOnRedisFailure verifies rollback for device assignment when Redis fails
func TestDeviceAssignmentRollbackOnRedisFailure(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "omnihub_rollback_device_test_*")
	if err != nil {
		t.Fatalf("failed to create temp directory: %v", err)
	}
	defer os.RemoveAll(tempDir)

	GlobalConfig = &Config{
		DBPath: filepath.Join(tempDir, "gateway_test.db"),
	}

	db, err := InitDatabase()
	if err != nil {
		t.Fatalf("failed to init database: %v", err)
	}
	defer db.Close()

	// Force Redis offline
	GlobalRedis = &RedisService{client: nil}

	ctx := context.Background()
	nodeID := "node-test-0001"
	var ep int32 = 1

	err = AssignDeviceTx(ctx, db, nodeID, ep, "테스트 조명", "space-01")
	if err == nil {
		t.Fatalf("expected AssignDeviceTx to fail due to Redis offline, but it returned no error")
	}

	// Verify that SQLite device registration was rolled back
	var count int
	err = db.QueryRow("SELECT COUNT(*) FROM device_registrations WHERE node_id = ? AND ep = ?", nodeID, ep).Scan(&count)
	if err != nil {
		t.Fatalf("failed to query device_registrations table: %v", err)
	}

	if count != 0 {
		t.Errorf("Atomic integrity violated! Device registration was stored in SQLite despite Redis mirroring failure")
	} else {
		t.Log("Device assignment transaction successfully rolled back upon Redis failure.")
	}
}
