package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/api/types/strslice"
	"github.com/docker/docker/client"
	"github.com/docker/go-connections/nat"

	cerrdefs "github.com/containerd/errdefs"
)

// ErrContainerNotFound — Inspect 대상 컨테이너 부재.
var ErrContainerNotFound = errors.New("container not found")

// 관리 라벨(reconcile·List 필터·무결성 백스톱).
const (
	labelManaged       = "omnihub.managed"        // = "true" (List 필터)
	labelExtension     = "omnihub.extension"      // = canonical name
	labelConfigVersion = "omnihub.config_version" // = strconv(config_version)

	// compose 자동 부착 라벨 — 코어 컨테이너 열거(ListAll, D12 §3). compose 가 모든 컨테이너에 박으므로
	// Supervisor 가 정적 코어 목록을 들 필요 없이 동적 발견한다(서비스 추가 시 코드 무변경).
	labelComposeProject = "com.docker.compose.project" // 열거 필터(= 자기 프로젝트, self-inspect 로 발견)
	labelComposeService = "com.docker.compose.service" // 코어 컨테이너 이름 출처(예 "gateway")
)

// envComposeProject — ListAll 프로젝트 필터 명시 오버라이드(미설정 시 self-inspect 발견, 하드코딩 회피).
const envComposeProject = "OMNIHUB_COMPOSE_PROJECT"

// 이미지 pull 데드라인(env OMNIHUB_PULL_TIMEOUT, Go duration). reconcile 은 단일 goroutine 순차 루프라
// 무응답 레지스트리에서 io.Copy(pull 스트림 배수)가 무한 블록하면 전 확장 수렴·crash-loop 관찰이 정지한다.
// pull 호출에만 데드라인을 씌워(로컬 fallback 의 ImageList 는 부모 ctx 유지) 멈춘 pull 을 끊고 다음 tick 재시도.
// 기본 5분 — 대용량 이미지/저속 링크의 정상 pull 을 끊지 않게 넉넉히(무한 hang 만 방지).
const (
	envPullTimeout     = "OMNIHUB_PULL_TIMEOUT"
	defaultPullTimeout = 5 * time.Minute
)

// pullTimeoutFromEnv 는 OMNIHUB_PULL_TIMEOUT 을 파싱한다(미설정·malformed·비양수 = 기본값).
func pullTimeoutFromEnv() time.Duration {
	if v := strings.TrimSpace(os.Getenv(envPullTimeout)); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			return d
		}
	}
	return defaultPullTimeout
}

// containerDisplayName 은 컨테이너 표시 이름을 라벨에서 끌어온다(D12 §3 이름 출처):
// 코어=com.docker.compose.service, 확장=omnihub.extension. 둘 다 없으면 ""(호출자가 컨테이너 이름 폴백).
// 코어·확장 라벨은 구조상 배타지만 동시 존재 시 코어(compose service)를 우선한다.
func containerDisplayName(labels map[string]string) string {
	if v := labels[labelComposeService]; v != "" {
		return v
	}
	return labels[labelExtension]
}

// dockerRuntime — Docker-compat Engine API 구현(Docker·Podman docker-compat 소켓 공통).
// DOCKER_HOST(client.FromEnv)로 소켓 지정 → 제품 교체 시 코드 무변경(extension-lifecycle §57).
type dockerRuntime struct {
	cli         *client.Client
	pullTimeout time.Duration
}

// NewDockerRuntime 은 환경(DOCKER_HOST 등)에서 클라이언트를 구성하고 API 버전을 협상한다.
func NewDockerRuntime() (Runtime, error) {
	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		return nil, fmt.Errorf("docker client: %w", err)
	}
	return &dockerRuntime{cli: cli, pullTimeout: pullTimeoutFromEnv()}, nil
}

func (r *dockerRuntime) Close() error { return r.cli.Close() }

// EnsureNetwork 는 네트워크가 없으면 bridge 로 생성한다(멱등 — 이미 있으면 no-op).
func (r *dockerRuntime) EnsureNetwork(ctx context.Context, name string) error {
	if _, err := r.cli.NetworkInspect(ctx, name, network.InspectOptions{}); err == nil {
		return nil // 이미 존재
	} else if !cerrdefs.IsNotFound(err) {
		return fmt.Errorf("network inspect %q: %w", name, err)
	}
	if _, err := r.cli.NetworkCreate(ctx, name, network.CreateOptions{Driver: "bridge"}); err != nil {
		if cerrdefs.IsConflict(err) {
			return nil // 경합 생성 — 멱등
		}
		return fmt.Errorf("network create %q: %w", name, err)
	}
	return nil
}

// ensureImage 는 이미지 준비를 보장한다 — pull 시도 → 실패 시 로컬 존재 확인(dev 로컬 빌드 이미지) →
// 둘 다 실패면 에러. prod(레지스트리 이미지)는 pull 성공으로 끝나고, dev(로컬 태그)는 로컬 fallback.
func (r *dockerRuntime) ensureImage(ctx context.Context, ref string) error {
	// pull 에만 데드라인 — 무응답 레지스트리가 reconcile 루프를 무한 블록하지 못하게(envPullTimeout).
	pullCtx, cancel := context.WithTimeout(ctx, r.pullTimeout)
	defer cancel()
	if err := r.PullImage(pullCtx, ref); err != nil {
		// 로컬 fallback 은 부모 ctx 로 — pull 타임아웃이 pullCtx 를 소진해도 로컬 빌드 이미지 기동을 막지 않게.
		imgs, lerr := r.cli.ImageList(ctx, image.ListOptions{
			Filters: filters.NewArgs(filters.Arg("reference", ref)),
		})
		if lerr == nil && len(imgs) > 0 {
			return nil // 로컬 이미지 사용(pull 실패 무시 — dev 로컬 빌드)
		}
		return fmt.Errorf("image %q: pull failed and not present locally: %w", ref, err)
	}
	return nil
}

// PullImage 는 이미지를 받고 응답 스트림을 끝까지 비운다(미배수 시 데몬 블록).
func (r *dockerRuntime) PullImage(ctx context.Context, ref string) error {
	rc, err := r.cli.ImagePull(ctx, ref, image.PullOptions{})
	if err != nil {
		return fmt.Errorf("image pull %q: %w", ref, err)
	}
	defer rc.Close()
	if _, err := io.Copy(io.Discard, rc); err != nil {
		return fmt.Errorf("drain image pull %q: %w", ref, err)
	}
	return nil
}

func (r *dockerRuntime) Create(ctx context.Context, spec ContainerSpec) (string, error) {
	if err := r.ensureImage(ctx, spec.Image); err != nil {
		return "", err
	}

	env := make([]string, 0, len(spec.Env))
	for k, v := range spec.Env {
		env = append(env, k+"="+v)
	}

	cfg := &container.Config{
		Image:  spec.Image,
		Env:    env,
		Labels: r.labels(spec),
	}
	if spec.ListenPort > 0 {
		port := nat.Port(fmt.Sprintf("%d/tcp", spec.ListenPort))
		cfg.ExposedPorts = nat.PortSet{port: struct{}{}}
	}

	mounts := make([]mount.Mount, 0, len(spec.Mounts))
	for _, m := range spec.Mounts {
		mounts = append(mounts, mount.Mount{
			Type: mount.TypeVolume, Source: m.Source, Target: m.Target, ReadOnly: m.ReadOnly,
		})
	}

	// 하드닝 셋(§57): cap-drop ALL · no-new-privileges · read-only rootfs.
	// userns: UsernsMode 미설정 = 데몬 userns-remap 상속(="host" 는 remap 해제이므로 설정하지 않음).
	hc := &container.HostConfig{
		CapDrop:        strslice.StrSlice{"ALL"},
		SecurityOpt:    []string{"no-new-privileges:true"},
		ReadonlyRootfs: true,
		// read-only rootfs 보완 — 쓰기 가능 임시 영역(앱 런타임 필수: /tmp·/run). nosuid·nodev 로 가드.
		// (영속 데이터는 volume_spec 관리볼륨; tmpfs 는 재시작 시 휘발.)
		Tmpfs: map[string]string{
			"/tmp": "rw,nosuid,nodev",
			"/run": "rw,nosuid,nodev",
		},
		Mounts:        mounts,
		RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyUnlessStopped},
	}
	hc.NanoCPUs = spec.NanoCPUs
	hc.Memory = spec.MemoryBytes
	if spec.PidsLimit > 0 {
		pids := spec.PidsLimit
		hc.PidsLimit = &pids
	}
	if spec.Network != "" {
		hc.NetworkMode = container.NetworkMode(spec.Network)
	}

	var netCfg *network.NetworkingConfig
	if spec.Network != "" {
		netCfg = &network.NetworkingConfig{
			EndpointsConfig: map[string]*network.EndpointSettings{spec.Network: {}},
		}
	}

	resp, err := r.cli.ContainerCreate(ctx, cfg, hc, netCfg, nil, spec.Name)
	if err != nil {
		return "", fmt.Errorf("container create %q: %w", spec.Name, err)
	}
	return resp.ID, nil
}

func (r *dockerRuntime) Start(ctx context.Context, id string) error {
	if err := r.cli.ContainerStart(ctx, id, container.StartOptions{}); err != nil {
		return fmt.Errorf("container start %q: %w", id, err)
	}
	return nil
}

func (r *dockerRuntime) Stop(ctx context.Context, id string) error {
	if err := r.cli.ContainerStop(ctx, id, container.StopOptions{}); err != nil {
		return fmt.Errorf("container stop %q: %w", id, err)
	}
	return nil
}

func (r *dockerRuntime) Remove(ctx context.Context, id string) error {
	// Force=true: 실행 중이어도 제거. 관리볼륨(named)은 별도 deprovision 경로에서 삭제(여기선 익명만).
	if err := r.cli.ContainerRemove(ctx, id, container.RemoveOptions{Force: true}); err != nil {
		return fmt.Errorf("container remove %q: %w", id, err)
	}
	return nil
}

func (r *dockerRuntime) RemoveVolume(ctx context.Context, name string) error {
	// force=true: 컨테이너 제거 후 호출되지만 경합·잔류 대비. 부재 볼륨은 무시(멱등).
	if err := r.cli.VolumeRemove(ctx, name, true); err != nil {
		if cerrdefs.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("volume remove %q: %w", name, err)
	}
	return nil
}

func (r *dockerRuntime) List(ctx context.Context) ([]ContainerInfo, error) {
	summaries, err := r.cli.ContainerList(ctx, container.ListOptions{
		All:     true, // 정지 컨테이너 포함(desired↔actual 대조)
		Filters: filters.NewArgs(filters.Arg("label", labelManaged+"=true")),
	})
	if err != nil {
		return nil, fmt.Errorf("container list: %w", err)
	}
	out := make([]ContainerInfo, 0, len(summaries))
	for _, s := range summaries {
		name := ""
		if len(s.Names) > 0 {
			name = strings.TrimPrefix(s.Names[0], "/")
		}
		out = append(out, ContainerInfo{
			ID:            s.ID,
			Name:          name,
			Running:       s.State == "running",
			ConfigVersion: parseConfigVersion(s.Labels),
			State:         s.State,
		})
	}
	return out, nil
}

func (r *dockerRuntime) Inspect(ctx context.Context, nameOrID string) (ContainerInfo, error) {
	resp, err := r.cli.ContainerInspect(ctx, nameOrID)
	if err != nil {
		if cerrdefs.IsNotFound(err) {
			return ContainerInfo{}, ErrContainerNotFound
		}
		return ContainerInfo{}, fmt.Errorf("container inspect %q: %w", nameOrID, err)
	}
	info := ContainerInfo{
		ID:            resp.ID,
		Name:          strings.TrimPrefix(resp.Name, "/"),
		ConfigVersion: -1,
		RestartCount:  int64(resp.RestartCount), // top-level(데몬 메타데이터) — State 아래 아님
	}
	if resp.State != nil {
		info.Running = resp.State.Running
		info.State = string(resp.State.Status)
		info.LastExitCode = int32(resp.State.ExitCode)
		info.LastFailedAt = resp.State.FinishedAt
	}
	if resp.Config != nil {
		info.ConfigVersion = parseConfigVersion(resp.Config.Labels)
	}
	return info, nil
}

// selfProject 는 Supervisor 자기 컨테이너를 inspect 해 com.docker.compose.project 라벨을 읽는다
// (환경 무관 — -p/디렉터리명 변화에 견고, 하드코딩 회피). env OMNIHUB_COMPOSE_PROJECT 우선(결정성).
// 발견 실패(compose 밖 dev 실행 등) = "" → ListAll 은 코어 열거를 생략하고 확장만 반환(graceful).
func (r *dockerRuntime) selfProject(ctx context.Context) string {
	if p := strings.TrimSpace(os.Getenv(envComposeProject)); p != "" {
		return p
	}
	host, err := os.Hostname() // compose 컨테이너 hostname = 컨테이너 ID(hostname 오버라이드 없음)
	if err != nil || host == "" {
		log.Warn("compose project 자기식별 실패(hostname) — 코어 열거 생략·확장만 반환", "err", err)
		return ""
	}
	resp, err := r.cli.ContainerInspect(ctx, host)
	if err != nil || resp.Config == nil {
		// 자기 inspect 실패 = "Supervisor up·열거 불가" 사각(진단이 healthy로 오인될 수 있음 — 가시화).
		log.Warn("compose project 자기식별 실패(self-inspect) — 코어 열거 생략·확장만 반환", "host", host, "err", err)
		return ""
	}
	project := resp.Config.Labels[labelComposeProject]
	if project == "" {
		// compose 밖 실행(dev bare) 등 — 정상 degrade지만 코어 미열거를 알 수 있게 남긴다.
		log.Warn("com.docker.compose.project 라벨 부재 — 코어 열거 생략·확장만 반환", "host", host)
	}
	return project
}

// ListAll 은 전 스택 컨테이너(코어 compose 프로젝트 ∪ 관리 확장)를 재시작 텔레메트리와 함께 반환한다
// (read-only — GetContainerStatus, D12 §3). union by container ID(코어·확장 배타지만 방어적 dedup),
// Supervisor 자기 포함(자기 compose 프로젝트 라벨로 자연 포함). 열거-후-소멸 경합은 건너뛴다(부분 실패 회피).
func (r *dockerRuntime) ListAll(ctx context.Context) ([]ContainerInfo, error) {
	type listed struct {
		id     string
		labels map[string]string
	}
	seen := map[string]struct{}{}
	var items []listed
	collect := func(args filters.Args) error {
		summaries, err := r.cli.ContainerList(ctx, container.ListOptions{All: true, Filters: args})
		if err != nil {
			return err
		}
		for _, s := range summaries {
			if _, ok := seen[s.ID]; ok {
				continue
			}
			seen[s.ID] = struct{}{}
			items = append(items, listed{id: s.ID, labels: s.Labels})
		}
		return nil
	}

	if project := r.selfProject(ctx); project != "" {
		if err := collect(filters.NewArgs(filters.Arg("label", labelComposeProject+"="+project))); err != nil {
			return nil, fmt.Errorf("list core containers: %w", err)
		}
	}
	if err := collect(filters.NewArgs(filters.Arg("label", labelManaged+"=true"))); err != nil {
		return nil, fmt.Errorf("list ext containers: %w", err)
	}

	out := make([]ContainerInfo, 0, len(items))
	for _, it := range items {
		info, err := r.Inspect(ctx, it.id)
		if err != nil {
			continue // 열거 직후 사라진 컨테이너 — 스킵
		}
		if n := containerDisplayName(it.labels); n != "" {
			info.Name = n // 코어는 compose service 라벨명(컨테이너명 nextomnihome-gateway-1 아님)
		}
		out = append(out, info)
	}
	return out, nil
}

func (r *dockerRuntime) labels(spec ContainerSpec) map[string]string {
	return map[string]string{
		labelManaged:       "true",
		labelExtension:     spec.Name,
		labelConfigVersion: strconv.FormatInt(spec.ConfigVersion, 10),
	}
}

// parseConfigVersion 은 라벨에서 config_version 을 파싱한다(부재·malformed = -1, stale 로 취급).
func parseConfigVersion(labels map[string]string) int64 {
	v, ok := labels[labelConfigVersion]
	if !ok {
		return -1
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return -1
	}
	return n
}
