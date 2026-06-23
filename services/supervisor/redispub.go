package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"

	"github.com/redis/go-redis/v9"
)

// Redis 미러 키(Supervisor 단독 writer — redis-keys §8).
const (
	sysExtensionsKey  = "omnihub:sys:extensions"
	sysServicesKey    = "omnihub:sys:services"
	extChangedChannel = "omnihub:event:sys:extensions_changed"
	// 레지스트리 평면 알림 — 확장은 Redis 무접근이라 Supervisor 가 코어 self-register 를 대행(ipc-contracts §8.1).
	// sys:services HSET↔service_manifest, HDEL↔service_down 을 코어 패턴과 동형으로 짝지어 발행한다.
	serviceManifestChannel = "omnihub:event:sys:service_manifest"
	serviceDownChannel     = "omnihub:event:sys:service_down"
)

// Publisher — sys:extensions(라이프사이클 미러)·sys:services(확장 manifest 등록) 발행. best-effort:
// 실패는 로깅만(supervisor.db 정본, reconcile 루프·X2 재미러가 치유). event 는 변화 시에만 발행(WS 스팸 방지).
type Publisher struct {
	rdb      *redis.Client
	log      *slog.Logger
	mu       sync.Mutex
	lastSnap map[string]string // name → 마지막 발행 스냅샷(extensions_changed 변화 감지)
	lastReg  map[string]string // name → 마지막 등록 manifest payload(service_manifest 변화 감지)
}

func NewPublisher(rdb *redis.Client, log *slog.Logger) *Publisher {
	return &Publisher{rdb: rdb, log: log, lastSnap: map[string]string{}, lastReg: map[string]string{}}
}

// PublishExtension 은 sys:extensions[name] 를 HSET 하고, 스냅샷이 바뀐 경우에만 변경 이벤트를 발행한다.
func (p *Publisher) PublishExtension(ctx context.Context, ext *Extension, actual string) {
	snap, err := extensionSnapshot(ext, actual)
	if err != nil {
		p.log.Error("snapshot marshal failed", "name", ext.Name, "err", err)
		return
	}
	if err := p.rdb.HSet(ctx, sysExtensionsKey, ext.Name, snap).Err(); err != nil {
		p.log.Warn("sys:extensions HSET failed", "name", ext.Name, "err", err)
		return
	}
	p.mu.Lock()
	changed := p.lastSnap[ext.Name] != string(snap)
	p.lastSnap[ext.Name] = string(snap)
	p.mu.Unlock()
	if changed {
		if err := p.rdb.Publish(ctx, extChangedChannel, ext.Name).Err(); err != nil {
			p.log.Warn("extensions_changed publish failed", "name", ext.Name, "err", err)
		}
	}
}

// UnpublishExtension 은 sys:extensions[name] 를 제거하고 변경 이벤트를 발행한다(Remove).
func (p *Publisher) UnpublishExtension(ctx context.Context, name string) {
	if err := p.rdb.HDel(ctx, sysExtensionsKey, name).Err(); err != nil {
		p.log.Warn("sys:extensions HDEL failed", "name", name, "err", err)
	}
	p.mu.Lock()
	delete(p.lastSnap, name)
	p.mu.Unlock()
	if err := p.rdb.Publish(ctx, extChangedChannel, name).Err(); err != nil {
		p.log.Warn("extensions_changed publish failed", "name", name, "err", err)
	}
}

// deriveExtContextCacheKeys 는 확장 manifest 의 context_contributions[] 에서 slot 만 선언된 항목에
// redis_cache_key = omnihub:state:ext:{name}:{slot} 를 도출해 채운다(extension-contract §114-115,
// extension-lifecycle §7.3). 확장(D20)은 키를 자유 명명하지 못하고 slot 만 선언하므로, 코어 manifest
// 동형으로 Supervisor 가 채워야 Agent(build_dynamic_extension_context)가 redis_cache_key 로 상태를
// 읽어 프롬프트에 주입한다. 키 prefix({name})는 relay 쓰기 토큰 신원과 일치해 격리(§5)와 정합.
// 이미 redis_cache_key 가 있으면(코어 서비스 동형) 보존한다.
func deriveExtContextCacheKeys(manifest map[string]any, name string) {
	raw, ok := manifest["context_contributions"].([]any)
	if !ok {
		return
	}
	for _, c := range raw {
		contrib, ok := c.(map[string]any)
		if !ok {
			continue
		}
		if existing, ok := contrib["redis_cache_key"].(string); ok && existing != "" {
			continue
		}
		slot, ok := contrib["slot"].(string)
		if !ok || slot == "" {
			continue
		}
		contrib["redis_cache_key"] = fmt.Sprintf("omnihub:state:ext:%s:%s", name, slot)
	}
}

// RegisterService 는 running 확장의 manifest(+sockets.grpc 주입)를 sys:services[name] 에 등록한다
// (Agent 도구 discovery·health-gating JOIN, §179·§607·§689). sys:health 는 relay.heartbeat 소관(별개).
func (p *Publisher) RegisterService(ctx context.Context, ext *Extension, port int) {
	manifest := map[string]any{}
	if ext.Manifest != "" {
		if err := json.Unmarshal([]byte(ext.Manifest), &manifest); err != nil {
			p.log.Warn("manifest parse failed", "name", ext.Name, "err", err)
			return
		}
	}
	manifest["name"] = ext.Name
	manifest["sockets"] = map[string]any{"grpc": fmt.Sprintf("%s:%d", ext.Name, port)}
	deriveExtContextCacheKeys(manifest, ext.Name) // slot → redis_cache_key 도출(extension-contract §114, lifecycle §7.3)
	payload, err := json.Marshal(manifest)
	if err != nil {
		p.log.Warn("manifest marshal failed", "name", ext.Name, "err", err)
		return
	}
	if err := p.rdb.HSet(ctx, sysServicesKey, ext.Name, payload).Err(); err != nil {
		p.log.Warn("sys:services HSET failed", "name", ext.Name, "err", err)
		return
	}
	// HSET 과 짝이 되는 등록 알림 — payload 가 바뀐 경우에만 발행(reconcile 매 사이클 스팸 방지).
	// 이를 받은 Agent 가 manifest.events[] 를 라이브 동적 구독·도구 등록한다(코어 service_manifest 와 동형).
	// X2 재미러는 소비자(Agent) self_heal(HGETALL sys:services)이 담당하므로 강제 재발행 불요.
	if p.markRegistered(ext.Name, string(payload)) {
		if err := p.rdb.Publish(ctx, serviceManifestChannel, ext.Name).Err(); err != nil {
			p.log.Warn("service_manifest publish failed", "name", ext.Name, "err", err)
		}
	}
}

// DeregisterService 는 sys:services[name] 를 제거한다(정지·remove — 도구 노출 종료).
func (p *Publisher) DeregisterService(ctx context.Context, name string) {
	if err := p.rdb.HDel(ctx, sysServicesKey, name).Err(); err != nil {
		p.log.Warn("sys:services HDEL failed", "name", name, "err", err)
	}
	// HDEL 과 짝이 되는 service_down — 직전에 등록(announce)된 경우에만 1회(running→정지 전이, 매 사이클 스팸 방지).
	if p.markDeregistered(name) {
		if err := p.rdb.Publish(ctx, serviceDownChannel, name).Err(); err != nil {
			p.log.Warn("service_down publish failed", "name", name, "err", err)
		}
	}
}

// markRegistered 는 등록 payload 변화를 감지하고 lastReg 를 갱신한다(service_manifest 발행 게이트, Redis 불요).
func (p *Publisher) markRegistered(name, payload string) (changed bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	changed = p.lastReg[name] != payload
	p.lastReg[name] = payload
	return
}

// markDeregistered 는 직전 등록 여부를 반환하고 lastReg 에서 제거한다(service_down 발행 게이트, Redis 불요).
func (p *Publisher) markDeregistered(name string) (wasRegistered bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, wasRegistered = p.lastReg[name]
	delete(p.lastReg, name)
	return
}
