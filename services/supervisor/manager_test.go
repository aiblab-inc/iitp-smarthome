package main

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"google.golang.org/protobuf/types/known/structpb"
)

func testManager(t *testing.T) *Manager {
	t.Helper()
	// ③a 경로(AddCatalogEntry/Provision/GetConfig)는 store 만 사용 — rt/signer nil 허용.
	return NewManager(context.Background(), openTestStore(t), nil, nil, slog.Default())
}

func mustStruct(t *testing.T, m map[string]any) *structpb.Struct {
	t.Helper()
	s, err := structpb.NewStruct(m)
	if err != nil {
		t.Fatalf("structpb: %v", err)
	}
	return s
}

func validEntry(name string) map[string]any {
	return map[string]any{
		"name":      name,
		"version":   "1.0.0",
		"image_url": "reg.example/" + name + "@sha256:abc",
		"env_schema": map[string]any{
			"API_KEY": map[string]any{"required": true},
			"REGION":  map[string]any{"required": false, "enum": []any{"kr", "us"}},
		},
		"manifest": map[string]any{"tools": []any{}}, // manifest.name/version 미선언(entry 정본 — 게이트 강제)
	}
}

func TestAddCatalogEntry(t *testing.T) {
	m := testManager(t)

	if err := m.AddCatalogEntry(mustStruct(t, validEntry("kma"))); err != nil {
		t.Fatalf("valid entry: %v", err)
	}
	if e, _ := m.store.Get("kma"); e.State != "cataloged" {
		t.Fatalf("state = %q, want cataloged", e.State)
	}

	// 중복 → ErrAlreadyExists.
	if err := m.AddCatalogEntry(mustStruct(t, validEntry("kma"))); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("dup: %v, want ErrAlreadyExists", err)
	}

	// 예약 코어명 충돌 → StructError.
	var se *StructError
	if err := m.AddCatalogEntry(mustStruct(t, validEntry("matter"))); !errors.As(err, &se) {
		t.Fatalf("reserved name: %v, want StructError", err)
	}

	// 잘못된 name → StructError.
	if err := m.AddCatalogEntry(mustStruct(t, validEntry("BAD_NAME"))); !errors.As(err, &se) {
		t.Fatalf("bad name: %v, want StructError", err)
	}

	// 필수 필드(image_url) 부재 → StructError.
	bad := validEntry("noimg")
	delete(bad, "image_url")
	if err := m.AddCatalogEntry(mustStruct(t, bad)); !errors.As(err, &se) {
		t.Fatalf("missing image_url: %v, want StructError", err)
	}
}

func TestProvisionValidation(t *testing.T) {
	m := testManager(t)
	if err := m.AddCatalogEntry(mustStruct(t, validEntry("kma"))); err != nil {
		t.Fatal(err)
	}

	var se *StructError

	// 자유 키(env_schema 밖) → StructError(거부).
	if _, err := m.Provision("kma", map[string]string{"FOO": "x"}); !errors.As(err, &se) {
		t.Fatalf("free key: %v, want StructError", err)
	}
	// 예약 env 덮어쓰기 → StructError.
	if _, err := m.Provision("kma", map[string]string{envExtToken: "x"}); !errors.As(err, &se) {
		t.Fatalf("reserved env: %v, want StructError", err)
	}

	// required(API_KEY) 미충족 → validation_failed(저장됨, config_version++).
	res, err := m.Provision("kma", map[string]string{"REGION": "kr"})
	if err != nil {
		t.Fatalf("provision(no api_key): %v", err)
	}
	if res.State != "validation_failed" || res.ConfigVersion != 1 || res.Msg == "" {
		t.Fatalf("got %+v, want validation_failed cv=1 msg≠''", res)
	}

	// enum 위반 → validation_failed.
	res, _ = m.Provision("kma", map[string]string{"API_KEY": "k", "REGION": "jp"})
	if res.State != "validation_failed" {
		t.Fatalf("enum violation: state=%q, want validation_failed", res.State)
	}

	// 정상 → validated.
	res, err = m.Provision("kma", map[string]string{"API_KEY": "k", "REGION": "us"})
	if err != nil || res.State != "validated" {
		t.Fatalf("valid provision: err=%v state=%q", err, res.State)
	}

	// running 중 재-Provision → FAILED_PRECONDITION.
	_ = m.store.SetState("kma", "running")
	if _, err := m.Provision("kma", map[string]string{"API_KEY": "k2"}); !errors.Is(err, ErrFailedPrecondition) {
		t.Fatalf("provision while running: %v, want ErrFailedPrecondition", err)
	}
}

func TestEnvMergeKeepExisting(t *testing.T) {
	// 기존 {API_KEY:old, REGION:kr}, 제출 {API_KEY:"", REGION:us}
	//   → API_KEY 빈값=유지(old), REGION=us 로 회전.
	schema := `{"API_KEY":{"required":true},"REGION":{"required":false}}`
	existing := `{"API_KEY":"old","REGION":"kr"}`
	merged, structE, msg := validateAndMergeEnv(schema, existing, map[string]string{"API_KEY": "", "REGION": "us"})
	if structE != nil || msg != "" {
		t.Fatalf("structE=%v msg=%q", structE, msg)
	}
	want := `{"API_KEY":"old","REGION":"us"}`
	if merged != want {
		t.Fatalf("merged=%s, want %s", merged, want)
	}
}

func TestProvisionNotFound(t *testing.T) {
	m := testManager(t)
	if _, err := m.Provision("ghost", nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("provision ghost: %v, want ErrNotFound", err)
	}
	if _, err := m.GetConfig("ghost"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("getconfig ghost: %v, want ErrNotFound", err)
	}
}
