package main

import (
	"context"
	"net"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/redis/go-redis/v9"
	"google.golang.org/grpc"

	pb "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/supervisor"
	"github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/shared-go/health"
	"github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/shared-go/logger"
)

var log = logger.New("supervisor")

// X2 — Redis reconnect 콜백(redis-keys §11.6). go-redis OnConnect 가 (재)연결마다 발화 →
// 소유 키 재미러(공개키 재발행 + 후속: sys:services 재등록·sys:extensions 재미러). scheduler 패턴 동형.
var (
	reconnectCB func()
	reconnectMu sync.Mutex
)

func setReconnectCallback(cb func()) {
	reconnectMu.Lock()
	reconnectCB = cb
	reconnectMu.Unlock()
}

func fireReconnect() {
	reconnectMu.Lock()
	cb := reconnectCB
	reconnectMu.Unlock()
	if cb != nil {
		go cb() // OnConnect 동기 실행 중 Redis I/O 금지 → 별도 goroutine
	}
}

func main() {
	log.Info("Starting OmniHub Supervisor (extension control plane)")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := LoadConfig()
	log.Info("config loaded", "listen", cfg.ListenAddr, "redis", cfg.RedisAddr, "db", cfg.DBPath)

	// 1. 제어망 Redis(TCP 단일 모델 — UDS 폐기). OnConnect → X2 재미러.
	rdb := redis.NewClient(&redis.Options{
		Addr:      cfg.RedisAddr,
		OnConnect: func(_ context.Context, _ *redis.Conn) error { fireReconnect(); return nil },
	})
	defer rdb.Close()

	// 2. supervisor.db (확장 정본 + 서명키, db-schema §8).
	store, err := OpenStore(cfg.DBPath)
	if err != nil {
		log.Error("failed to open supervisor.db", "err", err, "event", "service.startup_failed")
		os.Exit(1)
	}
	defer store.Close()
	log.Info("supervisor.db opened (WAL)")

	// 3. Ed25519 서명키 부트스트랩(자가생성 or 로드) + 공개키 Redis 발행(relay 검증용).
	signer, err := BootstrapSigner(ctx, store, rdb, log)
	if err != nil {
		log.Error("failed to bootstrap signer", "err", err, "event", "service.startup_failed")
		os.Exit(1)
	}

	// 4. 컨테이너 런타임(Docker-compat Engine API). 구성은 데몬 없이도 성공(버전 협상은 첫 호출 시).
	rt, err := NewDockerRuntime()
	if err != nil {
		log.Error("failed to init container runtime", "err", err, "event", "service.startup_failed")
		os.Exit(1)
	}
	defer rt.Close()
	log.Info("container runtime initialized (docker-compat)")

	// 5. 서비스 레이어(store+runtime+signer) — gRPC 어댑터와 reconcile 루프가 공유.
	mgr := NewManager(ctx, store, rt, signer, log)
	mgr.pub = NewPublisher(rdb, log)
	mgr.extNet = cfg.ExtNet
	// ext-net 보장은 reconcile 루프(부팅 1회 + 주기)가 수행(compose 미참조 ext-net 대비, 데몬 미준비 시 재시도).

	// 6. X2 재연결 시 재미러: 공개키 재발행 + sys:extensions·sys:services 재발행(supervisor.db 정본, §11.6).
	setReconnectCallback(func() {
		if err := signer.PublishPublicKey(ctx, rdb); err != nil {
			log.Warn("X2 re-publish public key failed", "err", err)
		}
		mgr.MirrorRedis()
	})

	// 7. self-heartbeat(sys:health:supervisor, 5s SET EX 15s — ipc-contracts §8.3).
	hbStop := health.StartHeartbeat(ctx, rdb, "supervisor", log)
	defer hbStop()

	// 8. reconcile 루프(desired↔actual 수렴 + Redis 미러). 부팅 1회 + 주기 + Enable/Disable kick.
	// WaitGroup 으로 종료 시 join — store.SetState 는 ctx 미수용이라 cancel() 만으로 in-flight 쓰기를
	// 끊지 못한다. join 없이 main 이 반환하면 deferred store.Close() 가 진행 중 SetState 와 레이스한다.
	var reconcileWg sync.WaitGroup
	reconcileWg.Add(1)
	go func() {
		defer reconcileWg.Done()
		mgr.RunReconcileLoop(ctx, cfg.ReconcileInterval)
	}()

	// 9. SupervisorService gRPC 서버(insecure — 코어-코어 네트워크 격리 단독, option 2).
	lis, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		log.Error("failed to listen", "addr", cfg.ListenAddr, "err", err, "event", "service.startup_failed")
		os.Exit(1)
	}
	grpcServer := grpc.NewServer()
	pb.RegisterSupervisorServiceServer(grpcServer, newSupervisorServer(mgr, log))
	// Serve 가 예기치 않게 조기 종료하면 main 에 알려 프로세스를 시끄럽게 죽인다(GracefulStop 시엔 nil 반환→무송신).
	serveErrCh := make(chan error, 1)
	go func() {
		log.Info("SupervisorService gRPC listening", "addr", cfg.ListenAddr)
		if serveErr := grpcServer.Serve(lis); serveErr != nil {
			serveErrCh <- serveErr
		}
	}()

	log.Info("supervisor bootstrap complete", "signing_kid", signer.Kid())

	// graceful shutdown.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	select {
	case <-sigCh:
		log.Info("shutdown signal received, stopping")
		grpcServer.GracefulStop()
		cancel()
		reconcileWg.Wait() // in-flight reconcile 완료 대기 후 반환 → deferred store.Close() 레이스 방지
	case serveErr := <-serveErrCh:
		// Serve 가 죽었는데 main 이 <-sigCh 로 영구 블록하면 heartbeat 가 healthy 를 계속 보고하는 silent
		// service-down 이 된다(제어플레인 무응답·관측 불가). 비정상 종료로 띄워 오케스트레이터가 재시작하게.
		log.Error("gRPC serve stopped unexpectedly, exiting", "err", serveErr, "event", "service.grpc_stopped")
		cancel()
		os.Exit(1)
	}
}
