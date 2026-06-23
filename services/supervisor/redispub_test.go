package main

import (
	"context"
	"encoding/json"
	"reflect"
	"sort"
	"testing"
)

// TestExtensionSnapshotContract 는 sys:extensions 스냅샷이 redis-keys §8 계약(키 5종, env 제외)을 지키는지 검증한다.
func TestExtensionSnapshotContract(t *testing.T) {
	ext := &Extension{
		Name:          "kma",
		Version:       "1.0.0",
		ImageURL:      "reg/kma@sha256:x",
		Description:   "weather",
		EnvSchema:     `{"API_KEY":{"required":true}}`,
		VolumeSpec:    `[{"name":"data","container_path":"/data"}]`,
		EnvJSON:       `{"API_KEY":"SECRET"}`, // 절대 스냅샷에 노출 금지
		ConfigVersion: 3,
		Desired:       "enabled",
		State:         "running",
	}
	raw, err := extensionSnapshot(ext, "running")
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	// 키 집합 = 정확히 {catalog, desired, actual, status, config_version}.
	got := make([]string, 0, len(m))
	for k := range m {
		got = append(got, k)
	}
	sort.Strings(got)
	want := []string{"actual", "catalog", "config_version", "desired", "status"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("snapshot keys = %v, want %v", got, want)
	}

	if m["desired"] != "enabled" || m["status"] != "running" || m["actual"] != "running" {
		t.Fatalf("unexpected fields: %+v", m)
	}
	// 비밀(env 값)이 어디에도 없어야 한다.
	if containsSecret(raw) {
		t.Fatalf("SECRET leaked into snapshot: %s", raw)
	}
	// catalog 에 env_schema 객체·volume_spec 배열이 복원됐는지.
	cat, ok := m["catalog"].(map[string]any)
	if !ok {
		t.Fatalf("catalog not object: %T", m["catalog"])
	}
	if _, ok := cat["env_schema"].(map[string]any); !ok {
		t.Fatalf("catalog.env_schema not object")
	}
	if _, ok := cat["volume_spec"].([]any); !ok {
		t.Fatalf("catalog.volume_spec not array")
	}
}

func containsSecret(b []byte) bool {
	return len(b) > 0 && bytesContains(b, []byte("SECRET"))
}

func bytesContains(haystack, needle []byte) bool {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if string(haystack[i:i+len(needle)]) == string(needle) {
			return true
		}
	}
	return false
}

// fakePublisher — extPublisher 발행 호출 기록(Redis 불요).
type fakePublisher struct {
	published    map[string]string // name → actual
	registered   map[string]bool
	unpublished  []string
	deregistered []string
}

func newFakePublisher() *fakePublisher {
	return &fakePublisher{published: map[string]string{}, registered: map[string]bool{}}
}

func (f *fakePublisher) PublishExtension(_ context.Context, ext *Extension, actual string) {
	f.published[ext.Name] = actual
}
func (f *fakePublisher) UnpublishExtension(_ context.Context, name string) {
	f.unpublished = append(f.unpublished, name)
}
func (f *fakePublisher) RegisterService(_ context.Context, ext *Extension, _ int) {
	f.registered[ext.Name] = true
}
func (f *fakePublisher) DeregisterService(_ context.Context, name string) {
	f.deregistered = append(f.deregistered, name)
	delete(f.registered, name)
}

// TestServiceManifestGating 은 service_manifest/service_down 발행 게이트가
// reconcile 매 사이클 재호출에도 변화 시 1회만 발행(스팸 방지)하는지 검증한다(redis-keys §8·ipc-contracts §8.1).
func TestServiceManifestGating(t *testing.T) {
	p := &Publisher{lastReg: map[string]string{}}

	// 최초 등록 → service_manifest 발행(changed=true).
	if !p.markRegistered("kma", "payload-v1") {
		t.Fatal("first register should publish service_manifest")
	}
	// 동일 payload 재등록(매 사이클) → 발행 안 함.
	if p.markRegistered("kma", "payload-v1") {
		t.Fatal("unchanged re-register must NOT re-publish (spam)")
	}
	// manifest 변경(재provision) → 재발행.
	if !p.markRegistered("kma", "payload-v2") {
		t.Fatal("changed manifest should re-publish service_manifest")
	}

	// 등록됐던 서비스 deregister → service_down 1회.
	if !p.markDeregistered("kma") {
		t.Fatal("deregister of registered service should publish service_down")
	}
	// 이미 내려간 서비스 재deregister(매 사이클) → 발행 안 함.
	if p.markDeregistered("kma") {
		t.Fatal("deregister of unregistered service must NOT publish (spam)")
	}
	// 등록된 적 없는 서비스 deregister → 발행 안 함.
	if p.markDeregistered("never") {
		t.Fatal("deregister of never-registered service must NOT publish")
	}
}

func TestReconcileAllPublishesAndRegisters(t *testing.T) {
	m, _, store := reconcileManager(t)
	fp := newFakePublisher()
	m.pub = fp
	validatedExt(t, m, "kma")
	_ = store.SetDesired("kma", "enabled")

	m.ReconcileAll(context.Background())

	// 컨테이너 running → sys:extensions actual=running + sys:services 등록.
	if fp.published["kma"] != "running" {
		t.Fatalf("published actual = %q, want running", fp.published["kma"])
	}
	if !fp.registered["kma"] {
		t.Fatal("expected RegisterService for running extension")
	}

	// disable 수렴 → deregister.
	_ = store.SetDesired("kma", "disabled")
	m.ReconcileAll(context.Background())
	if fp.registered["kma"] {
		t.Fatal("expected DeregisterService after disable")
	}
	if fp.published["kma"] != "stopped" {
		t.Fatalf("published actual after disable = %q, want stopped", fp.published["kma"])
	}
}

func TestRemoveUnpublishes(t *testing.T) {
	m, _, store := reconcileManager(t)
	fp := newFakePublisher()
	m.pub = fp
	validatedExt(t, m, "kma")
	_ = store.SetDesired("kma", "enabled")
	m.ReconcileAll(context.Background())

	if err := m.Remove("kma"); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if len(fp.unpublished) != 1 || fp.unpublished[0] != "kma" {
		t.Fatalf("unpublished = %v, want [kma]", fp.unpublished)
	}
}

// 확장 manifest 의 context_contributions[] 는 slot 만 선언한다(extension-contract §114-115).
// Supervisor 가 manifest 기록 시 redis_cache_key = omnihub:state:ext:{name}:{slot} 를 도출해
// 채워야 Agent(build_dynamic_extension_context)가 상태를 읽어 프롬프트에 주입한다(lifecycle §7.3).
// 도출 누락 시 kma 날씨가 발행돼도 Agent HomeContext 에 반영되지 못한다(라이브 E2E 2026-06-23 갭2).
func TestDeriveExtContextCacheKeys(t *testing.T) {
	manifest := map[string]any{
		"name": "kma",
		"context_contributions": []any{
			map[string]any{"section_title": "현재 야외 기상 실황", "slot": "current", "format_template": "기온 {temp}"},
			map[string]any{"section_title": "야외 기상 단기 예보", "slot": "forecast"},
			// 이미 redis_cache_key 가 있으면(코어 동형) 보존한다.
			map[string]any{"section_title": "기존", "slot": "x", "redis_cache_key": "omnihub:state:device:keep"},
			// slot 도 redis_cache_key 도 없으면 건드리지 않는다.
			map[string]any{"section_title": "슬롯없음"},
		},
	}

	deriveExtContextCacheKeys(manifest, "kma")

	cc := manifest["context_contributions"].([]any)
	get := func(i int) map[string]any { return cc[i].(map[string]any) }

	if got := get(0)["redis_cache_key"]; got != "omnihub:state:ext:kma:current" {
		t.Fatalf("current contrib redis_cache_key = %v, want omnihub:state:ext:kma:current", got)
	}
	if got := get(1)["redis_cache_key"]; got != "omnihub:state:ext:kma:forecast" {
		t.Fatalf("forecast contrib redis_cache_key = %v, want omnihub:state:ext:kma:forecast", got)
	}
	if got := get(2)["redis_cache_key"]; got != "omnihub:state:device:keep" {
		t.Fatalf("existing redis_cache_key must be preserved, got %v", got)
	}
	if _, has := get(3)["redis_cache_key"]; has {
		t.Fatalf("slot 없는 contrib 에는 redis_cache_key 를 만들면 안 된다")
	}
}

// 도출 키 prefix 는 {name} 이라 확장 격리(relay 토큰 신원과 일치, §5)와 정합해야 한다.
func TestDeriveExtContextCacheKeysUsesName(t *testing.T) {
	manifest := map[string]any{
		"context_contributions": []any{
			map[string]any{"slot": "current"},
		},
	}
	deriveExtContextCacheKeys(manifest, "indoor_air")
	cc := manifest["context_contributions"].([]any)
	if got := cc[0].(map[string]any)["redis_cache_key"]; got != "omnihub:state:ext:indoor_air:current" {
		t.Fatalf("redis_cache_key = %v, want omnihub:state:ext:indoor_air:current", got)
	}
}
