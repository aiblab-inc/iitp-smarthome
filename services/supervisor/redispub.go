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
	sysExtensionsKey   = "omnihub:sys:extensions"
	sysServicesKey     = "omnihub:sys:services"
	extChangedChannel  = "omnihub:event:sys:extensions_changed"
)

// Publisher — sys:extensions(라이프사이클 미러)·sys:services(확장 manifest 등록) 발행. best-effort:
// 실패는 로깅만(supervisor.db 정본, reconcile 루프·X2 재미러가 치유). event 는 변화 시에만 발행(WS 스팸 방지).
type Publisher struct {
	rdb      *redis.Client
	log      *slog.Logger
	mu       sync.Mutex
	lastSnap map[string]string // name → 마지막 발행 스냅샷(event 변화 감지)
}

func NewPublisher(rdb *redis.Client, log *slog.Logger) *Publisher {
	return &Publisher{rdb: rdb, log: log, lastSnap: map[string]string{}}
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
	payload, err := json.Marshal(manifest)
	if err != nil {
		p.log.Warn("manifest marshal failed", "name", ext.Name, "err", err)
		return
	}
	if err := p.rdb.HSet(ctx, sysServicesKey, ext.Name, payload).Err(); err != nil {
		p.log.Warn("sys:services HSET failed", "name", ext.Name, "err", err)
	}
}

// DeregisterService 는 sys:services[name] 를 제거한다(정지·remove — 도구 노출 종료).
func (p *Publisher) DeregisterService(ctx context.Context, name string) {
	if err := p.rdb.HDel(ctx, sysServicesKey, name).Err(); err != nil {
		p.log.Warn("sys:services HDEL failed", "name", name, "err", err)
	}
}
