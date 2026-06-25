package main

import (
	"context"
	"testing"

	"google.golang.org/protobuf/types/known/emptypb"
)

// seedContainer 는 fakeRuntime 에 텔레메트리 보유 컨테이너를 직접 적재한다(ListAll 경로 테스트용).
func seedContainer(f *fakeRuntime, c *fakeContainer) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.byName[c.name] = c
	f.byID[c.id] = c
}

// GetContainerStatus 핸들러는 ListAll 결과(전 스택 텔레메트리)를 proto 로 가공 없이 매핑한다(D12 §3).
func TestGetContainerStatusMapping(t *testing.T) {
	m, fr, _ := reconcileManager(t)
	seedContainer(fr, &fakeContainer{id: "gw-id", name: "gateway", running: true, state: "running"})
	seedContainer(fr, &fakeContainer{
		id: "mt-id", name: "matter", state: "restarting",
		restartCount: 7, lastExitCode: 1, lastFailedAt: "2026-06-25T00:00:00Z",
	})
	srv := newSupervisorServer(m, m.log)

	resp, err := srv.GetContainerStatus(context.Background(), &emptypb.Empty{})
	if err != nil {
		t.Fatalf("GetContainerStatus: %v", err)
	}
	if len(resp.GetContainers()) != 2 {
		t.Fatalf("len = %d, want 2", len(resp.GetContainers()))
	}
	by := map[string]*containerStatusView{}
	for _, c := range resp.GetContainers() {
		by[c.GetName()] = &containerStatusView{
			restart: c.GetRestartCount(), exit: c.GetLastExitCode(),
			failedAt: c.GetLastFailedAt(), state: c.GetState(),
		}
	}
	if gw := by["gateway"]; gw == nil || gw.state != "running" || gw.restart != 0 {
		t.Fatalf("gateway view = %+v", gw)
	}
	mt := by["matter"]
	if mt == nil || mt.state != "restarting" || mt.restart != 7 || mt.exit != 1 || mt.failedAt != "2026-06-25T00:00:00Z" {
		t.Fatalf("matter view = %+v", mt)
	}
}

type containerStatusView struct {
	restart  int64
	exit     int32
	failedAt string
	state    string
}

// containerDisplayName 은 GetContainerStatus 열거 시 컨테이너 표시 이름을 라벨에서 끌어온다
// (DESIGN D12 §3 이름 출처): 코어=com.docker.compose.service, 확장=omnihub.extension.
// 둘 다 없으면 ""(호출자가 컨테이너 이름으로 폴백). 코어·확장 라벨은 구조상 배타지만 동시 존재 시
// 코어(compose service)를 우선한다.
func TestContainerDisplayName(t *testing.T) {
	cases := []struct {
		name   string
		labels map[string]string
		want   string
	}{
		{"compose service (core)", map[string]string{labelComposeService: "gateway"}, "gateway"},
		{"extension", map[string]string{labelExtension: "kma"}, "kma"},
		{"both → compose wins", map[string]string{labelComposeService: "supervisor", labelExtension: "x"}, "supervisor"},
		{"neither", map[string]string{"foo": "bar"}, ""},
		{"nil map", nil, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := containerDisplayName(c.labels); got != c.want {
				t.Fatalf("containerDisplayName(%v) = %q, want %q", c.labels, got, c.want)
			}
		})
	}
}
