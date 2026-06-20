package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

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
	labelExtension     = "omnihub.extension"       // = canonical name
	labelConfigVersion = "omnihub.config_version"  // = strconv(config_version)
)

// dockerRuntime — Docker-compat Engine API 구현(Docker·Podman docker-compat 소켓 공통).
// DOCKER_HOST(client.FromEnv)로 소켓 지정 → 제품 교체 시 코드 무변경(extension-lifecycle §57).
type dockerRuntime struct {
	cli *client.Client
}

// NewDockerRuntime 은 환경(DOCKER_HOST 등)에서 클라이언트를 구성하고 API 버전을 협상한다.
func NewDockerRuntime() (Runtime, error) {
	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		return nil, fmt.Errorf("docker client: %w", err)
	}
	return &dockerRuntime{cli: cli}, nil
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
	if err := r.PullImage(ctx, ref); err != nil {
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
	}
	if resp.State != nil {
		info.Running = resp.State.Running
		info.State = resp.State.Status
	}
	if resp.Config != nil {
		info.ConfigVersion = parseConfigVersion(resp.Config.Labels)
	}
	return info, nil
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
