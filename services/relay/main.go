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

	pb "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/relay"
	"github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/shared-go/health"
	"github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/shared-go/logger"
)

var log = logger.New("relay")

// X2 — Redis reconnect 콜백(redis-keys §11.6). (재)연결마다 발화 → Supervisor 공개키 재읽기.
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
		go cb() // OnConnect 동기 경로에서 Redis I/O 금지
	}
}

func main() {
	log.Info("Starting OmniHub relay (extension data plane)")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := LoadConfig()
	log.Info("config loaded", "listen", cfg.ListenAddr, "redis", cfg.RedisAddr)

	rdb := redis.NewClient(&redis.Options{
		Addr:      cfg.RedisAddr,
		OnConnect: func(_ context.Context, _ *redis.Conn) error { fireReconnect(); return nil },
	})
	defer rdb.Close()

	// 검증기: Supervisor 공개키 로드(부팅 best-effort — 부재 시 fail-closed, kid-miss lazy 재읽기가 부팅 경쟁 치유).
	verifier := NewVerifier(rdb, log)
	if err := verifier.Reload(ctx); err != nil {
		log.Warn("initial signing key load failed (will lazy-reload on first token)", "err", err)
	}
	setReconnectCallback(func() { verifier.ReloadAsync(ctx) })

	writer := NewWriter(rdb)
	limiter := newRateLimiter(cfg.RatePerSec, cfg.RateBurst)
	srv := newRelayServer(verifier, writer, limiter, cfg.PayloadMaxBytes, log)

	// self-heartbeat(sys:health:relay — relay 도 코어 서비스, 5s SET EX 15s).
	hbStop := health.StartHeartbeat(ctx, rdb, "relay", log)
	defer hbStop()

	lis, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		log.Error("failed to listen", "addr", cfg.ListenAddr, "err", err)
		os.Exit(1)
	}
	grpcServer := grpc.NewServer(grpc.UnaryInterceptor(srv.authInterceptor))
	pb.RegisterRelayServiceServer(grpcServer, srv)
	// Serve 가 예기치 않게 조기 종료하면 main 에 알려 프로세스를 시끄럽게 죽인다(GracefulStop 시엔 nil 반환→무송신).
	serveErrCh := make(chan error, 1)
	go func() {
		log.Info("RelayService gRPC listening", "addr", cfg.ListenAddr)
		if serveErr := grpcServer.Serve(lis); serveErr != nil {
			serveErrCh <- serveErr
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	select {
	case <-sigCh:
		log.Info("shutdown signal received, stopping")
		grpcServer.GracefulStop()
		cancel()
	case serveErr := <-serveErrCh:
		// Serve 가 죽었는데 main 이 <-sigCh 로 영구 블록하면 heartbeat 가 healthy 를 계속 보고하는 silent
		// service-down 이 된다(데이터플레인 무응답·관측 불가). 비정상 종료로 띄워 오케스트레이터가 재시작하게.
		log.Error("gRPC serve stopped unexpectedly, exiting", "err", serveErr, "event", "service.grpc_stopped")
		cancel()
		os.Exit(1)
	}
}
