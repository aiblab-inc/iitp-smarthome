package main

import "context"

// Runtime — 컨테이너 런타임 추상화(extension-lifecycle §57). 첫 구현 = Docker-compat Engine API
// (Docker·Podman 공통 표면, runtime_docker.go). 제품 교체 시 소켓 경로만 바뀌도록 docker 타입을
// 이 경계 밖으로 누출시키지 않는다. desired↔actual reconcile 의 actual 진실 = 이 인터페이스(§8.4).
type Runtime interface {
	// EnsureNetwork 는 확장 부착 네트워크(ext-net)가 없으면 생성한다(멱등). Supervisor 가 확장 런타임
	// 소유자이므로 부팅 시 ext-net 존재를 보장한다(compose 미참조 네트워크 미생성 대비).
	EnsureNetwork(ctx context.Context, name string) error
	// PullImage 는 이미지를 미리 받는다(Provision 정적 검증의 image-pull 가능성 확인 — §8.4).
	PullImage(ctx context.Context, ref string) error
	// Create 는 명세대로 컨테이너를 생성한다(이미지 pull 포함). 미기동 상태로 ID 반환.
	Create(ctx context.Context, spec ContainerSpec) (id string, err error)
	Start(ctx context.Context, id string) error
	Stop(ctx context.Context, id string) error
	Remove(ctx context.Context, id string) error
	// RemoveVolume 은 관리 named volume 을 삭제한다(deprovision — Remove RPC, §8.5).
	RemoveVolume(ctx context.Context, name string) error
	// List 는 Supervisor 관리(omnihub.managed) 확장 컨테이너만 반환한다(reconcile·재미러).
	List(ctx context.Context) ([]ContainerInfo, error)
	// ListAll 은 전 스택 컨테이너(코어 compose 프로젝트 ∪ 관리 확장)를 재시작 텔레메트리와 함께
	// read-only 로 반환한다(crash-loop 가시성 — GetContainerStatus, DESIGN D12 §3). Supervisor 자기 포함.
	ListAll(ctx context.Context) ([]ContainerInfo, error)
	// Inspect 는 이름 또는 ID 로 1개 컨테이너 상태를 반환한다(없으면 ErrContainerNotFound).
	Inspect(ctx context.Context, nameOrID string) (ContainerInfo, error)
	Close() error
}

// ContainerSpec — 런타임-비의존 컨테이너 생성 명세(카탈로그 run-spec + Supervisor 주입값에서 구성).
type ContainerSpec struct {
	Name          string            // 컨테이너 이름 = 확장 canonical name(ext-net service-name DNS)
	Image         string            // image_url(digest 권장 — §8.5)
	Env           map[string]string // 저장 env + 주입 예약 3종(OMNIHUB_EXT_TOKEN·OMNIHUB_RELAY_GRPC·OMNIHUB_LISTEN_PORT, §7.3)
	ListenPort    int               // OMNIHUB_LISTEN_PORT — 확장 CallTool gRPC 노출 포트(ext-net)
	Network       string            // 부착 네트워크(ext-net)
	Mounts        []VolumeMount     // volume_spec 관리 볼륨(사용자 입력 아님)
	NanoCPUs      int64             // CPU 한도(10^-9 CPU 단위 — resource_limits.cpus 환산)
	MemoryBytes   int64             // 메모리 한도(bytes)
	PidsLimit     int64             // PID 한도(resource_limits.pids — fork 폭탄 방어)
	ConfigVersion int64             // 컨테이너 라벨(reconcile 무결성 백스톱 — §8.4)
}

// VolumeMount — 관리 named volume 마운트(volume_spec).
type VolumeMount struct {
	Source   string // named volume 이름(Supervisor 관리)
	Target   string // 컨테이너 내부 경로
	ReadOnly bool
}

// ContainerInfo — List/Inspect 결과(actual 상태).
type ContainerInfo struct {
	ID            string
	Name          string
	Running       bool
	ConfigVersion int64  // 라벨 omnihub.config_version 파싱(없으면 -1)
	State         string // running|exited|created|restarting|...
	RestartCount  int64  // Docker RestartCount(데몬 유지 누적 — crash-loop 신호, D12 §3). List 경로는 0.
	LastExitCode  int32  // State.ExitCode(마지막 종료 코드). List 경로는 0.
	LastFailedAt  string // State.FinishedAt(RFC3339; 미종료 시 zero-time). List 경로는 빈 문자열.
}
