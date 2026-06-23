package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func newSpacesServer(t *testing.T) (*GatewayServer, func()) {
	t.Helper()
	tempDir, err := os.MkdirTemp("", "omnihub_spaces_test_*")
	if err != nil {
		t.Fatalf("tempdir: %v", err)
	}
	GlobalConfig = &Config{DBPath: filepath.Join(tempDir, "gw.db"), MockAuth: false}
	db, err := InitDatabase()
	if err != nil {
		t.Fatalf("db: %v", err)
	}
	mr, err := miniredis.Run()
	if err != nil {
		t.Fatalf("miniredis: %v", err)
	}
	GlobalRedis = &RedisService{client: redis.NewClient(&redis.Options{Addr: mr.Addr()})}
	return &GatewayServer{db: db}, func() { db.Close(); mr.Close(); os.RemoveAll(tempDir) }
}

func spacesPOST(bodyJSON string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/api/spaces", strings.NewReader(bodyJSON))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-User-Id", "u-1")
	req.Header.Set("X-User-Scopes", tykScopes("omnihub:resident"))
	return req
}

// spaceRows reads (id,name) pairs from gateway.db for assertions.
func spaceRows(t *testing.T, s *GatewayServer) map[string]string {
	t.Helper()
	rows, err := s.db.QueryContext(context.Background(), "SELECT id, name FROM spaces")
	if err != nil {
		t.Fatalf("query spaces: %v", err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			t.Fatalf("scan: %v", err)
		}
		out[id] = name
	}
	return out
}

func postSpace(t *testing.T, s *GatewayServer, bodyJSON string) string {
	t.Helper()
	rec := httptest.NewRecorder()
	s.handleSpaces(rec, spacesPOST(bodyJSON))
	if rec.Result().StatusCode != http.StatusCreated {
		t.Fatalf("POST %s: expected 201, got %d", bodyJSON, rec.Result().StatusCode)
	}
	var resp struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(rec.Result().Body).Decode(&resp); err != nil {
		t.Fatalf("decode resp: %v", err)
	}
	return resp.ID
}

// TestSpaces_PostGeneratesServerID verifies POST {name} returns a server-generated id
// and persists it (GAP B — client no longer supplies id).
func TestSpaces_PostGeneratesServerID(t *testing.T) {
	server, done := newSpacesServer(t)
	defer done()

	id := postSpace(t, server, `{"name":"거실"}`)
	if id == "" {
		t.Fatal("server must return a non-empty id")
	}
	if !strings.HasPrefix(id, "space-") {
		t.Errorf("expected opaque server id (space-…), got %q", id)
	}
	if got := spaceRows(t, server)[id]; got != "거실" {
		t.Errorf("space not persisted under server id: %q -> %q", id, got)
	}
}

// TestSpaces_PostIgnoresClientID verifies a client-supplied id is ignored — the server
// always mints its own (no client authority over space ids).
func TestSpaces_PostIgnoresClientID(t *testing.T) {
	server, done := newSpacesServer(t)
	defer done()

	id := postSpace(t, server, `{"id":"hacker-chosen","name":"안방"}`)
	if id == "hacker-chosen" {
		t.Fatal("server must ignore client-supplied id")
	}
	rows := spaceRows(t, server)
	if _, ok := rows["hacker-chosen"]; ok {
		t.Error("client id must not be persisted")
	}
	if rows[id] != "안방" {
		t.Errorf("space persisted under server id expected, got %+v", rows)
	}
}

// TestSpaces_PostMissingName verifies a POST without name is 400.
func TestSpaces_PostMissingName(t *testing.T) {
	server, done := newSpacesServer(t)
	defer done()
	rec := httptest.NewRecorder()
	server.handleSpaces(rec, spacesPOST(`{}`))
	if rec.Result().StatusCode != http.StatusBadRequest {
		t.Errorf("expected 400 for missing name, got %d", rec.Result().StatusCode)
	}
}

// TestSpaces_PostAppendOnly verifies two POSTs with the same name yield two distinct
// spaces (append-only — no server dedup; wizard reconcile is the client's job).
func TestSpaces_PostAppendOnly(t *testing.T) {
	server, done := newSpacesServer(t)
	defer done()

	id1 := postSpace(t, server, `{"name":"주방"}`)
	id2 := postSpace(t, server, `{"name":"주방"}`)
	if id1 == id2 {
		t.Fatalf("append-only: expected distinct ids, got %q twice", id1)
	}
	rows := spaceRows(t, server)
	if len(rows) != 2 {
		t.Errorf("expected 2 spaces, got %d: %+v", len(rows), rows)
	}
}
