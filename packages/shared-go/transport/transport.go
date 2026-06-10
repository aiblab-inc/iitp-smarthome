// Package transport resolves a gRPC endpoint target string into the concrete
// listen/dial forms for both UDS and loopback TCP.
//
// Convention (shared by all OmniHub services):
//   - "unix:/abs/path"  → Unix Domain Socket (운영 기본/보안 사양)
//   - "host:port"       → 루프백 TCP (개발환경 옵션, CLAUDE.md IPC 예외)
//
// 미설정 시 각 서비스가 기존 UDS 소켓 경로를 기본값으로 주입한다.
package transport

import (
	"net"
	"strings"
)

// Endpoint is a resolved gRPC endpoint.
type Endpoint struct {
	UDS  bool   // true면 Unix Domain Socket, false면 TCP
	Path string // UDS일 때 소켓 파일 절대경로
	Addr string // TCP일 때 host:port
}

// Resolve parses a target string ("unix:/path" or "host:port") into an Endpoint.
func Resolve(target string) Endpoint {
	if rest, ok := strings.CutPrefix(target, "unix:"); ok {
		p := "/" + strings.TrimLeft(rest, "/")
		return Endpoint{UDS: true, Path: p}
	}
	return Endpoint{UDS: false, Addr: target}
}

// Listen returns the (network, address) pair for net.Listen.
func (e Endpoint) Listen() (network, address string) {
	if e.UDS {
		return "unix", e.Path
	}
	// TCP: 전 인터페이스 bind (":port"). dial 은 host:port 그대로(DialTarget) 사용 —
	// 멀티컨테이너에서 bind=:port / dial=peer:port 로 분리돼야 한다.
	if _, port, err := net.SplitHostPort(e.Addr); err == nil {
		return "tcp", ":" + port
	}
	return "tcp", e.Addr
}

// DialTarget returns a grpc.NewClient target string.
// UDS는 기존 동작과 동일하게 "unix://"+path 형식으로 재구성한다.
func (e Endpoint) DialTarget() string {
	if e.UDS {
		return "unix://" + e.Path
	}
	return e.Addr
}
