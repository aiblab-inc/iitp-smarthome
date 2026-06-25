package main

import (
	"os"
	"strconv"
)

// envCrashLoopTicks — crash-loop 판정 임계(연속 재시작 reconcile 틱 수). 기본 3(틱 10s → ~30s).
const envCrashLoopTicks = "SUPERVISOR_CRASHLOOP_TICKS"
const defaultCrashLoopTicks = 3

// crashLoopEvent — observe 가 새로 감지한 crash-loop 진입(edge). 로그 페이로드 원천.
type crashLoopEvent struct {
	Name             string
	RestartCount     int64
	ConsecutiveTicks int
	LastExitCode     int32
}

// crashLoopDetector — reconcile tick 주기 관찰자(D12 §3, logging.md §6-6). 컨테이너별 Docker
// RestartCount **델타**를 틱마다 추적해 "연속 K틱 매 틱 증가"를 crash-loop 로 **edge-trigger** 판정한다
// (전이 1회 발화 · 안정 틱에 재무장 — 코드베이스 edge-trigger 로깅 규범). 절대 RestartCount 가 아니라
// 델타 기반이라 부팅 전 누적분·과거 1회 재시작은 무시한다.
//
// 한계: backoff-cap 초저속 루프(reconcile 틱 사이 1회 미만 재시작)는 안정 틱이 연속을 끊어 미발화 —
// 이 경우는 /admin/system pull(GetContainerStatus)의 누적 restart_count 가 커버한다(가시성 이중화).
//
// 단일 reconcile 고루틴에서만 호출되므로 동기화 불요(GetContainerStatus RPC 는 이 상태를 안 건드림).
type crashLoopDetector struct {
	threshold int              // 연속 재시작 틱 K
	lastCount map[string]int64 // 직전 틱 RestartCount(컨테이너 이름 키 — recreate 가로질러 안정)
	consec    map[string]int   // 연속 재시작(델타>0) 틱 수
	flagged   map[string]bool  // 이미 crash-loop 발화함(edge — 재발화 억제)
}

func newCrashLoopDetector(threshold int) *crashLoopDetector {
	if threshold < 1 {
		threshold = 1
	}
	return &crashLoopDetector{
		threshold: threshold,
		lastCount: map[string]int64{},
		consec:    map[string]int{},
		flagged:   map[string]bool{},
	}
}

// crashLoopTicksFromEnv 는 임계를 env 에서 읽는다(미설정·malformed·<1 = 기본 3).
func crashLoopTicksFromEnv() int {
	if v := os.Getenv(envCrashLoopTicks); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 {
			return n
		}
	}
	return defaultCrashLoopTicks
}

// observe 는 1틱의 전 스택 스냅샷을 받아 RestartCount 델타를 갱신하고, 이번 틱에 새로 crash-loop 에
// 진입한 컨테이너 목록을 반환한다(edge). 호출자(reconcile 루프)가 반환분만 로그한다.
func (d *crashLoopDetector) observe(infos []ContainerInfo) []crashLoopEvent {
	var fired []crashLoopEvent
	seen := make(map[string]bool, len(infos))
	for _, in := range infos {
		seen[in.Name] = true
		prev, known := d.lastCount[in.Name]
		d.lastCount[in.Name] = in.RestartCount

		switch {
		case !known || in.RestartCount < prev:
			// 첫 관측(baseline) 또는 카운트 역행(recreate→0): 미발화·재무장.
			d.consec[in.Name] = 0
			d.flagged[in.Name] = false
			continue
		case in.RestartCount > prev:
			d.consec[in.Name]++
		default:
			// 안정 틱(델타 0): 연속 끊김 → 재무장.
			d.consec[in.Name] = 0
			d.flagged[in.Name] = false
			continue
		}

		if d.consec[in.Name] >= d.threshold && !d.flagged[in.Name] {
			d.flagged[in.Name] = true
			fired = append(fired, crashLoopEvent{
				Name:             in.Name,
				RestartCount:     in.RestartCount,
				ConsecutiveTicks: d.consec[in.Name],
				LastExitCode:     in.LastExitCode,
			})
		}
	}
	// 사라진 컨테이너 추적 상태 정리(map 무한 성장 방지).
	for name := range d.lastCount {
		if !seen[name] {
			delete(d.lastCount, name)
			delete(d.consec, name)
			delete(d.flagged, name)
		}
	}
	return fired
}
