package main

import (
	"crypto/ed25519"
	"path/filepath"
	"testing"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := OpenStore(filepath.Join(t.TempDir(), "supervisor_test.db"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func sampleCatalog(name string) Extension {
	return Extension{
		Name:      name,
		Version:   "1.0.0",
		ImageURL:  "registry.example/" + name + "@sha256:abc",
		EnvSchema: `{"API_KEY":{"required":true}}`,
		Manifest:  `{"name":"` + name + `","tools":[]}`,
	}
}

func TestCatalogLifecycle(t *testing.T) {
	s := openTestStore(t)

	if err := s.InsertCatalog(sampleCatalog("kma")); err != nil {
		t.Fatalf("InsertCatalog: %v", err)
	}

	// 초기 상태: cataloged / disabled / config_version=0.
	e, err := s.Get("kma")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if e.State != "cataloged" || e.Desired != "disabled" || e.ConfigVersion != 0 {
		t.Fatalf("unexpected initial row: state=%q desired=%q cv=%d", e.State, e.Desired, e.ConfigVersion)
	}

	// 중복 name = UNIQUE 위반(호출부가 ALREADY_EXISTS 매핑).
	if err := s.InsertCatalog(sampleCatalog("kma")); err == nil {
		t.Fatal("expected duplicate InsertCatalog to fail")
	}

	// Provision: env 저장 + config_version++ + validated.
	cv, err := s.SaveProvision("kma", `{"API_KEY":"v1"}`, "validated", "")
	if err != nil {
		t.Fatalf("SaveProvision: %v", err)
	}
	if cv != 1 {
		t.Fatalf("config_version = %d, want 1", cv)
	}

	// 재-Provision: 검증 실패도 config_version++ 저장(extension-lifecycle §8.4).
	cv, err = s.SaveProvision("kma", `{"API_KEY":""}`, "validation_failed", "API_KEY required")
	if err != nil {
		t.Fatalf("SaveProvision(fail): %v", err)
	}
	if cv != 2 {
		t.Fatalf("config_version = %d, want 2", cv)
	}
	e, _ = s.Get("kma")
	if e.State != "validation_failed" || e.ValidationMsg != "API_KEY required" {
		t.Fatalf("unexpected after failed provision: state=%q msg=%q", e.State, e.ValidationMsg)
	}

	// desired/state 전이.
	if err := s.SetDesired("kma", "enabled"); err != nil {
		t.Fatalf("SetDesired: %v", err)
	}
	if err := s.SetState("kma", "running"); err != nil {
		t.Fatalf("SetState: %v", err)
	}
	e, _ = s.Get("kma")
	if e.Desired != "enabled" || e.State != "running" {
		t.Fatalf("unexpected after transitions: desired=%q state=%q", e.Desired, e.State)
	}

	// List.
	if list, err := s.List(); err != nil || len(list) != 1 {
		t.Fatalf("List: %v len=%d", err, len(list))
	}

	// Delete = deprovision.
	if err := s.Delete("kma"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := s.Get("kma"); err != ErrNotFound {
		t.Fatalf("Get after delete: %v, want ErrNotFound", err)
	}
}

func TestNotFoundMapping(t *testing.T) {
	s := openTestStore(t)
	if _, err := s.Get("ghost"); err != ErrNotFound {
		t.Fatalf("Get ghost: %v, want ErrNotFound", err)
	}
	if _, err := s.SaveProvision("ghost", "{}", "validated", ""); err != ErrNotFound {
		t.Fatalf("SaveProvision ghost: %v, want ErrNotFound", err)
	}
	if err := s.SetDesired("ghost", "enabled"); err != ErrNotFound {
		t.Fatalf("SetDesired ghost: %v, want ErrNotFound", err)
	}
	if err := s.Delete("ghost"); err != ErrNotFound {
		t.Fatalf("Delete ghost: %v, want ErrNotFound", err)
	}
}

func TestSigningKeyRotation(t *testing.T) {
	s := openTestStore(t)

	if _, err := s.CurrentSigningKey(); err != ErrNotFound {
		t.Fatalf("CurrentSigningKey empty: %v, want ErrNotFound", err)
	}

	pub1, priv1, _ := ed25519.GenerateKey(nil)
	if err := s.InsertCurrentKey(SigningKey{Kid: "k1", PrivateKey: priv1, PublicKey: pub1}); err != nil {
		t.Fatalf("InsertCurrentKey k1: %v", err)
	}
	cur, err := s.CurrentSigningKey()
	if err != nil || cur.Kid != "k1" || !cur.IsCurrent {
		t.Fatalf("current after k1: %v kid=%q current=%v", err, cur.Kid, cur.IsCurrent)
	}

	// 회전: k2 가 현행, k1 은 is_current=0 으로 잔존(검증 유예).
	pub2, priv2, _ := ed25519.GenerateKey(nil)
	if err := s.InsertCurrentKey(SigningKey{Kid: "k2", PrivateKey: priv2, PublicKey: pub2}); err != nil {
		t.Fatalf("InsertCurrentKey k2: %v", err)
	}
	cur, _ = s.CurrentSigningKey()
	if cur.Kid != "k2" {
		t.Fatalf("current after rotation = %q, want k2", cur.Kid)
	}
	// 라운드트립 무결성.
	if !ed25519.PrivateKey(cur.PrivateKey).Equal(priv2) {
		t.Fatal("private key roundtrip mismatch")
	}
}
