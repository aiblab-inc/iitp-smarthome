package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// deploy/seeds/*.json 의 임베드 manifest 가 AddCatalogEntry 게이트(validateExtManifest)를 통과하는지
// 정합 검증 — seed↔게이트 드리프트 회귀 방어(라이브 E2E 2026-06-23 kma flat-string events 재발 차단,
// D32 ui 블록 포함). 시드는 §8.5 외부 카탈로그 서비스의 dev 대역이므로 같은 게이트를 넘어야 한다.
func TestDeploySeedsPassManifestGate(t *testing.T) {
	seeds, err := filepath.Glob(filepath.Join("..", "..", "deploy", "seeds", "*.json"))
	if err != nil || len(seeds) == 0 {
		t.Skipf("no seeds found (glob err=%v)", err)
	}
	for _, path := range seeds {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%s: read: %v", path, err)
		}
		var seed struct {
			Entry struct {
				Name     string         `json:"name"`
				Manifest map[string]any `json:"manifest"`
			} `json:"entry"`
		}
		if err := json.Unmarshal(b, &seed); err != nil {
			t.Fatalf("%s: parse: %v", path, err)
		}
		if seed.Entry.Name == "" || seed.Entry.Manifest == nil {
			continue // 카탈로그 entry 형식이 아닌 seed(예: home-seed 계열)는 게이트 대상 아님
		}
		if err := validateExtManifest(seed.Entry.Manifest); err != nil {
			t.Errorf("%s: manifest rejected by AddCatalogEntry gate: %v", path, err)
		}
	}
}
