package main

import (
	"context"
	"crypto/ed25519"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"
)

// fakeRuntime — 인메모리 Runtime 구현(reconcile 로직 단위 검증용, Docker 데몬 불요).
type fakeRuntime struct {
	mu           sync.Mutex
	byName       map[string]*fakeContainer
	byID         map[string]*fakeContainer
	createdSpecs []ContainerSpec
	removedVols  []string
	seq          int
	// TOCTOU 테스트용 배리어(nil=무동작): Create 진입 시 createStarted 로 신호하고 createRelease 가 닫힐 때까지 블록.
	// reconcileOne 이 lifeMu 를 쥔 채 Create 안에서 멈추도록 해 동시 Remove 의 락 경합을 결정적으로 재현한다.
	createStarted chan struct{}
	createRelease chan struct{}
}

type fakeContainer struct {
	id      string
	name    string
	running bool
	cv      int64
	// ListAll 텔레메트리(GetContainerStatus 테스트용 — reconcile 경로는 미사용).
	restartCount int64
	lastExitCode int32
	lastFailedAt string
	state        string
}

func newFakeRuntime() *fakeRuntime {
	return &fakeRuntime{byName: map[string]*fakeContainer{}, byID: map[string]*fakeContainer{}}
}

func (f *fakeRuntime) EnsureNetwork(context.Context, string) error { return nil }

func (f *fakeRuntime) PullImage(context.Context, string) error { return nil }

func (f *fakeRuntime) Create(_ context.Context, spec ContainerSpec) (string, error) {
	// 배리어 — f.mu 획득 전(컨테이너 등록 전)에 블록해야 동시 Remove 의 Inspect 가 "부재"를 보게 된다(레이스 재현).
	if f.createStarted != nil {
		f.createStarted <- struct{}{}
	}
	if f.createRelease != nil {
		<-f.createRelease
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seq++
	c := &fakeContainer{id: spec.Name + "-id", name: spec.Name, cv: spec.ConfigVersion}
	f.byName[spec.Name] = c
	f.byID[c.id] = c
	f.createdSpecs = append(f.createdSpecs, spec)
	return c.id, nil
}

func (f *fakeRuntime) Start(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c := f.byID[id]; c != nil {
		c.running = true
	}
	return nil
}

func (f *fakeRuntime) Stop(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c := f.byID[id]; c != nil {
		c.running = false
	}
	return nil
}

func (f *fakeRuntime) Remove(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c := f.byID[id]; c != nil {
		delete(f.byName, c.name)
		delete(f.byID, id)
	}
	return nil
}

func (f *fakeRuntime) RemoveVolume(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removedVols = append(f.removedVols, name)
	return nil
}

func (f *fakeRuntime) List(context.Context) ([]ContainerInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []ContainerInfo
	for _, c := range f.byName {
		out = append(out, ContainerInfo{ID: c.id, Name: c.name, Running: c.running, ConfigVersion: c.cv})
	}
	return out, nil
}

func (f *fakeRuntime) ListAll(context.Context) ([]ContainerInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []ContainerInfo
	for _, c := range f.byName {
		out = append(out, ContainerInfo{
			ID: c.id, Name: c.name, Running: c.running, ConfigVersion: c.cv,
			State: c.state, RestartCount: c.restartCount, LastExitCode: c.lastExitCode, LastFailedAt: c.lastFailedAt,
		})
	}
	return out, nil
}

func (f *fakeRuntime) Inspect(_ context.Context, name string) (ContainerInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.byName[name]
	if !ok {
		return ContainerInfo{}, ErrContainerNotFound
	}
	return ContainerInfo{ID: c.id, Name: c.name, Running: c.running, ConfigVersion: c.cv}, nil
}

func (f *fakeRuntime) Close() error { return nil }

func testSigner() *Signer {
	pub, priv, _ := ed25519.GenerateKey(nil)
	return &Signer{kid: "test-kid", priv: priv, pub: pub, log: slog.Default()}
}

// validatedExt 는 카탈로그 적재 + Provision(validated)까지 진행한 확장을 만든다.
func validatedExt(t *testing.T, m *Manager, name string) {
	t.Helper()
	if err := m.AddCatalogEntry(mustStruct(t, validEntry(name))); err != nil {
		t.Fatalf("AddCatalogEntry: %v", err)
	}
	if res, err := m.Provision(name, map[string]string{"API_KEY": "k", "REGION": "kr"}); err != nil || res.State != "validated" {
		t.Fatalf("Provision: err=%v state=%v", err, res)
	}
}

func reconcileManager(t *testing.T) (*Manager, *fakeRuntime, *Store) {
	t.Helper()
	store := openTestStore(t)
	fr := newFakeRuntime()
	m := NewManager(context.Background(), store, fr, testSigner(), slog.Default())
	return m, fr, store
}

func TestReconcileEnableCreatesAndInjectsEnv(t *testing.T) {
	m, fr, store := reconcileManager(t)
	validatedExt(t, m, "kma")
	_ = store.SetDesired("kma", "enabled")

	if err := m.reconcileOne(context.Background(), "kma"); err != nil {
		t.Fatalf("reconcileOne: %v", err)
	}

	// 컨테이너 생성·기동, 상태 running.
	info, err := fr.Inspect(context.Background(), "kma")
	if err != nil || !info.Running {
		t.Fatalf("inspect: err=%v running=%v", err, info.Running)
	}
	if e, _ := store.Get("kma"); e.State != "running" {
		t.Fatalf("state = %q, want running", e.State)
	}

	// 예약 env 3종 주입 + 사용자 env 보존 확인.
	if len(fr.createdSpecs) != 1 {
		t.Fatalf("createdSpecs = %d, want 1", len(fr.createdSpecs))
	}
	env := fr.createdSpecs[0].Env
	if env[envExtToken] == "" || env[envRelayGRPC] != relayGRPCAddr || env[envListenPort] == "" {
		t.Fatalf("reserved env not injected: %+v", env)
	}
	if env["API_KEY"] != "k" {
		t.Fatalf("user env API_KEY = %q, want k", env["API_KEY"])
	}
	// 토큰은 PASETO v4.public.
	if got := env[envExtToken]; len(got) < 10 || got[:10] != "v4.public." {
		t.Fatalf("token not PASETO v4.public: %q", got)
	}
}

func TestReconcileStaleRecreate(t *testing.T) {
	m, fr, store := reconcileManager(t)
	validatedExt(t, m, "kma")
	_ = store.SetDesired("kma", "enabled")
	if err := m.reconcileOne(context.Background(), "kma"); err != nil {
		t.Fatal(err)
	}
	// config_version 을 올린다(재-provision 흐름 모사).
	_ = store.SetState("kma", "disabled")
	if _, err := m.Provision("kma", map[string]string{"REGION": "us"}); err != nil {
		t.Fatal(err)
	}
	_ = store.SetDesired("kma", "enabled")

	// 라벨(구 cv) ≠ db(신 cv) → 재생성.
	if err := m.reconcileOne(context.Background(), "kma"); err != nil {
		t.Fatalf("reconcileOne recreate: %v", err)
	}
	if len(fr.createdSpecs) != 2 {
		t.Fatalf("createdSpecs = %d, want 2 (recreate)", len(fr.createdSpecs))
	}
	info, _ := fr.Inspect(context.Background(), "kma")
	if e, _ := store.Get("kma"); info.ConfigVersion != e.ConfigVersion {
		t.Fatalf("container cv=%d != db cv=%d", info.ConfigVersion, e.ConfigVersion)
	}
}

func TestReconcileDisableStops(t *testing.T) {
	m, fr, store := reconcileManager(t)
	validatedExt(t, m, "kma")
	_ = store.SetDesired("kma", "enabled")
	_ = m.reconcileOne(context.Background(), "kma")

	_ = store.SetDesired("kma", "disabled")
	if err := m.reconcileOne(context.Background(), "kma"); err != nil {
		t.Fatalf("reconcileOne disable: %v", err)
	}
	info, _ := fr.Inspect(context.Background(), "kma")
	if info.Running {
		t.Fatal("container still running after disable")
	}
	if e, _ := store.Get("kma"); e.State != "disabled" {
		t.Fatalf("state = %q, want disabled", e.State)
	}
}

func TestEnablePrecondition(t *testing.T) {
	m, _, store := reconcileManager(t)
	if err := m.AddCatalogEntry(mustStruct(t, validEntry("kma"))); err != nil {
		t.Fatal(err)
	}
	// cataloged 상태에서 Enable → FAILED_PRECONDITION.
	if err := m.Enable("kma"); !errors.Is(err, ErrFailedPrecondition) {
		t.Fatalf("enable from cataloged: %v, want FAILED_PRECONDITION", err)
	}
	// validated → 수락(desired=enabled 동기 설정).
	if _, err := m.Provision("kma", map[string]string{"API_KEY": "k"}); err != nil {
		t.Fatal(err)
	}
	if err := m.Enable("kma"); err != nil {
		t.Fatalf("enable from validated: %v", err)
	}
	if e, _ := store.Get("kma"); e.Desired != "enabled" {
		t.Fatalf("desired = %q, want enabled", e.Desired)
	}
}

// TestRemoveReconcileNoOrphan 은 reconcileOne 컨테이너 생성과 동시 Remove 의 TOCTOU(고아 컨테이너)를
// lifeMu 직렬화가 막는지 검증한다. 배리어로 reconcileOne 을 Create 한가운데(lifeMu 보유) 멈춘 뒤 Remove 를
// 병행 기동 → 락 없으면 Remove 가 행만 지우고 reconcileOne 이 컨테이너를 만들어 고아가 남는다.
// 불변식: store 행이 없으면 컨테이너도 없어야 한다(고아 부재). 수정 전엔 실패, 수정 후엔 통과(-race 권장).
func TestRemoveReconcileNoOrphan(t *testing.T) {
	m, fr, store := reconcileManager(t)
	validatedExt(t, m, "kma")
	_ = store.SetDesired("kma", "enabled")

	fr.createStarted = make(chan struct{})
	fr.createRelease = make(chan struct{})

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = m.reconcileOne(context.Background(), "kma") // Create 안에서 블록(lifeMu 보유)
	}()
	<-fr.createStarted // reconcileOne 이 Create 한가운데 — lifeMu 점유 확정

	removeDone := make(chan error, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		removeDone <- m.Remove("kma") // 수정 후: lifeMu 대기 / 수정 전: 즉시 진행해 행 삭제
	}()

	// Remove 가 lifeMu 를 잡으려(수정 후) 또는 행을 지우려(수정 전) 시도할 시간을 준 뒤 Create 를 풀어준다.
	time.Sleep(50 * time.Millisecond)
	close(fr.createRelease)
	wg.Wait()

	if rerr := <-removeDone; rerr != nil {
		t.Fatalf("Remove: %v", rerr)
	}
	// 불변식: 행이 없으면 컨테이너도 없어야 한다(고아 금지).
	_, gerr := store.Get("kma")
	rowGone := errors.Is(gerr, ErrNotFound)
	_, ierr := fr.Inspect(context.Background(), "kma")
	containerGone := errors.Is(ierr, ErrContainerNotFound)
	if rowGone && !containerGone {
		t.Fatal("orphan: store 행은 삭제됐는데 컨테이너가 남음(TOCTOU 미방지)")
	}
	// Remove 가 마지막에 직렬화됐으므로 둘 다 없어야 정상(행·컨테이너 모두 정리).
	if !rowGone || !containerGone {
		t.Fatalf("정리 미완: rowGone=%v containerGone=%v", rowGone, containerGone)
	}
}

func TestRemoveDeprovisions(t *testing.T) {
	m, fr, store := reconcileManager(t)
	// volume_spec 포함 엔트리.
	entry := validEntry("kma")
	entry["volume_spec"] = []any{map[string]any{"name": "data", "container_path": "/data"}}
	if err := m.AddCatalogEntry(mustStruct(t, entry)); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Provision("kma", map[string]string{"API_KEY": "k"}); err != nil {
		t.Fatal(err)
	}
	_ = store.SetDesired("kma", "enabled")
	_ = m.reconcileOne(context.Background(), "kma")

	if err := m.Remove("kma"); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	// 컨테이너 제거 + 행 삭제 + 관리볼륨 삭제.
	if _, err := fr.Inspect(context.Background(), "kma"); err != ErrContainerNotFound {
		t.Fatalf("container still present: %v", err)
	}
	if _, err := store.Get("kma"); err != ErrNotFound {
		t.Fatalf("row still present: %v", err)
	}
	if len(fr.removedVols) != 1 || fr.removedVols[0] != "omnihub-ext-kma-data" {
		t.Fatalf("removedVols = %v, want [omnihub-ext-kma-data]", fr.removedVols)
	}
}
