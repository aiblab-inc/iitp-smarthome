package main

import (
	"sort"
	"testing"
)

func ci(name string, rc int64) ContainerInfo { return ContainerInfo{Name: name, RestartCount: rc} }

func firedNames(evs []crashLoopEvent) []string {
	out := make([]string, 0, len(evs))
	for _, e := range evs {
		out = append(out, e.Name)
	}
	sort.Strings(out)
	return out
}

// 연속 K틱 RestartCount 증가 시 1회 edge 발화. 첫 관측(baseline)·일회성 재시작은 미발화.
func TestCrashLoopFiresAfterKConsecutiveTicks(t *testing.T) {
	d := newCrashLoopDetector(3)
	// tick1: 첫 관측 = baseline, 발화 없음(부팅 전 누적분 무시).
	if evs := d.observe([]ContainerInfo{ci("a", 5)}); len(evs) != 0 {
		t.Fatalf("baseline tick fired: %v", firedNames(evs))
	}
	// tick2~3: 매 틱 증가 → consec 1,2 (아직 K=3 미만).
	if evs := d.observe([]ContainerInfo{ci("a", 6)}); len(evs) != 0 {
		t.Fatalf("consec=1 fired: %v", firedNames(evs))
	}
	if evs := d.observe([]ContainerInfo{ci("a", 9)}); len(evs) != 0 {
		t.Fatalf("consec=2 fired: %v", firedNames(evs))
	}
	// tick4: consec=3 == K → 발화.
	evs := d.observe([]ContainerInfo{ci("a", 12)})
	if got := firedNames(evs); len(got) != 1 || got[0] != "a" {
		t.Fatalf("consec=3 want fire [a], got %v", got)
	}
	if evs[0].RestartCount != 12 || evs[0].ConsecutiveTicks != 3 {
		t.Fatalf("event payload = %+v", evs[0])
	}
	// tick5: 계속 증가해도 재발화 없음(edge — 이미 flagged).
	if evs := d.observe([]ContainerInfo{ci("a", 15)}); len(evs) != 0 {
		t.Fatalf("re-fired while flagged: %v", firedNames(evs))
	}
}

// 일회성 재시작(증가 후 안정)은 발화하지 않는다.
func TestCrashLoopOneOffNoFire(t *testing.T) {
	d := newCrashLoopDetector(3)
	d.observe([]ContainerInfo{ci("a", 0)}) // baseline
	d.observe([]ContainerInfo{ci("a", 1)}) // consec=1 (한 번 재시작)
	d.observe([]ContainerInfo{ci("a", 1)}) // 안정 → consec 리셋
	d.observe([]ContainerInfo{ci("a", 1)}) // 여전히 안정
	if evs := d.observe([]ContainerInfo{ci("a", 1)}); len(evs) != 0 {
		t.Fatalf("one-off restart fired: %v", firedNames(evs))
	}
}

// 안정 틱이 연속을 끊으면 재무장한다(다음 루프 에피소드에 다시 발화).
func TestCrashLoopRearmsAfterStableTick(t *testing.T) {
	d := newCrashLoopDetector(2)
	d.observe([]ContainerInfo{ci("a", 0)})                            // baseline
	d.observe([]ContainerInfo{ci("a", 1)})                            // consec=1
	if evs := d.observe([]ContainerInfo{ci("a", 2)}); len(evs) != 1 { // consec=2 → fire
		t.Fatalf("first episode want fire, got %v", firedNames(evs))
	}
	d.observe([]ContainerInfo{ci("a", 2)})                            // 안정 → 재무장(flag clear, consec 0)
	d.observe([]ContainerInfo{ci("a", 3)})                            // consec=1
	if evs := d.observe([]ContainerInfo{ci("a", 4)}); len(evs) != 1 { // consec=2 → 재발화
		t.Fatalf("second episode want fire, got %v", firedNames(evs))
	}
}

// recreate(RestartCount 역행→0)는 baseline 리셋 — 오발화 없음.
func TestCrashLoopRecreateResets(t *testing.T) {
	d := newCrashLoopDetector(2)
	d.observe([]ContainerInfo{ci("a", 10)}) // baseline
	d.observe([]ContainerInfo{ci("a", 11)}) // consec=1
	// 재생성: 카운트가 0으로 역행 → 리셋(미발화).
	if evs := d.observe([]ContainerInfo{ci("a", 0)}); len(evs) != 0 {
		t.Fatalf("recreate fired: %v", firedNames(evs))
	}
	d.observe([]ContainerInfo{ci("a", 1)})                            // consec=1 (새 baseline 이후)
	if evs := d.observe([]ContainerInfo{ci("a", 2)}); len(evs) != 1 { // consec=2 → fire
		t.Fatalf("post-recreate loop want fire, got %v", firedNames(evs))
	}
}

// 스냅샷에서 사라진 컨테이너의 추적 상태는 정리된다(map 무한 성장 방지).
func TestCrashLoopCleansUpVanished(t *testing.T) {
	d := newCrashLoopDetector(2)
	d.observe([]ContainerInfo{ci("a", 0), ci("b", 0)})
	d.observe([]ContainerInfo{ci("a", 1)}) // b 사라짐
	if _, ok := d.lastCount["b"]; ok {
		t.Fatal("vanished container 'b' state not cleaned up")
	}
	if _, ok := d.lastCount["a"]; !ok {
		t.Fatal("surviving container 'a' state dropped")
	}
}

// 여러 컨테이너 독립 추적.
func TestCrashLoopIndependentPerContainer(t *testing.T) {
	d := newCrashLoopDetector(2)
	d.observe([]ContainerInfo{ci("a", 0), ci("b", 0)})        // baseline
	d.observe([]ContainerInfo{ci("a", 1), ci("b", 0)})        // a consec=1, b 안정
	evs := d.observe([]ContainerInfo{ci("a", 2), ci("b", 0)}) // a consec=2 → fire, b 안정
	if got := firedNames(evs); len(got) != 1 || got[0] != "a" {
		t.Fatalf("want only a fire, got %v", got)
	}
}
