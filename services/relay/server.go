package main

import (
	"context"
	"errors"
	"log/slog"
	"regexp"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	pb "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/relay"
)

// 신원 토큰 metadata 키(메시지 바디 아님 — relay.proto). slot/type 는 공격자 제어라 charset = 보안 경계.
const extTokenMetaKey = "x-ext-token"

// slot/type 은 [a-z0-9_] 만 — Redis 키(state:ext:{name}:{slot})에 연결되므로 `:`·`*` 등 탈출 차단.
var slotTypeRe = regexp.MustCompile(`^[a-z0-9_]+$`)

type ctxKey int

const ctxKeyName ctxKey = 0

// relayServer — RelayService 구현. 인증·레이트리밋은 인터셉터(중앙 정책 단일 지점), 페이로드/charset 검증은 메서드.
type relayServer struct {
	pb.UnimplementedRelayServiceServer
	verifier   *Verifier
	writer     *Writer
	limiter    *rateLimiter
	payloadMax int
	log        *slog.Logger
}

func newRelayServer(v *Verifier, w *Writer, l *rateLimiter, payloadMax int, log *slog.Logger) *relayServer {
	return &relayServer{verifier: v, writer: w, limiter: l, payloadMax: payloadMax, log: log}
}

// authInterceptor 는 x-ext-token 을 검증해 service_name 을 ctx 에 싣고, 확장별 레이트리밋을 집행한다(§5).
func (s *relayServer) authInterceptor(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return nil, status.Error(codes.Unauthenticated, "missing metadata")
	}
	toks := md.Get(extTokenMetaKey)
	if len(toks) == 0 || toks[0] == "" {
		return nil, status.Error(codes.Unauthenticated, "missing x-ext-token")
	}
	name, err := s.verifier.Verify(ctx, toks[0])
	if err != nil {
		if errors.Is(err, ErrNoKey) {
			return nil, status.Error(codes.Unauthenticated, "no verification key (fail-closed)")
		}
		return nil, status.Error(codes.Unauthenticated, "invalid token")
	}
	if !s.limiter.allow(name) {
		return nil, status.Error(codes.ResourceExhausted, "rate limit exceeded")
	}
	return handler(context.WithValue(ctx, ctxKeyName, name), req)
}

func nameFrom(ctx context.Context) string {
	n, _ := ctx.Value(ctxKeyName).(string)
	return n
}

func (s *relayServer) PublishState(ctx context.Context, req *pb.PublishStateRequest) (*emptypb.Empty, error) {
	name := nameFrom(ctx)
	if !slotTypeRe.MatchString(req.GetSlot()) {
		return nil, status.Error(codes.InvalidArgument, "invalid slot (allowed [a-z0-9_])")
	}
	if sz := proto.Size(req.GetState()); sz > s.payloadMax {
		return nil, status.Errorf(codes.InvalidArgument, "state too large (%d > %d bytes)", sz, s.payloadMax)
	}
	if err := s.writer.PublishState(ctx, name, req.GetSlot(), req.GetState()); err != nil {
		return nil, status.Errorf(codes.Internal, "publish state: %v", err)
	}
	return &emptypb.Empty{}, nil
}

func (s *relayServer) EmitEvent(ctx context.Context, req *pb.EmitEventRequest) (*emptypb.Empty, error) {
	name := nameFrom(ctx)
	if !slotTypeRe.MatchString(req.GetType()) {
		return nil, status.Error(codes.InvalidArgument, "invalid type (allowed [a-z0-9_])")
	}
	if sz := proto.Size(req.GetPayload()); sz > s.payloadMax {
		return nil, status.Errorf(codes.InvalidArgument, "payload too large (%d > %d bytes)", sz, s.payloadMax)
	}
	if err := s.writer.EmitEvent(ctx, name, req.GetType(), req.GetPayload()); err != nil {
		return nil, status.Errorf(codes.Internal, "emit event: %v", err)
	}
	return &emptypb.Empty{}, nil
}

func (s *relayServer) Heartbeat(ctx context.Context, _ *pb.HeartbeatRequest) (*emptypb.Empty, error) {
	name := nameFrom(ctx)
	if err := s.writer.Heartbeat(ctx, name); err != nil {
		return nil, status.Errorf(codes.Internal, "heartbeat: %v", err)
	}
	return &emptypb.Empty{}, nil
}
