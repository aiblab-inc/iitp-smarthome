// ext-seed — dev 카탈로그 seed 도구(§9 외부 카탈로그 서비스 대역). Gateway+카탈로그가 할 일을
// 그대로 흉내내 Supervisor gRPC(AddCatalogEntry→Provision→Enable)를 1회 호출한다. core-net 1회성,
// 네트워크 격리 단독이라 토큰 불요(option 2). 부팅 seed 아님(§283 정합) — 명시적 dev 스캐폴드.
//
// 사용: SEED_FILE=<json> SUPERVISOR_GRPC=supervisor:50056 ext-seed
// JSON: {"entry": {<카탈로그 엔트리 §8.5>}, "env": {<사용자 env>}, "enable": true}
package main

import (
	"context"
	"encoding/json"
	"os"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	pb "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/supervisor"
	"github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/shared-go/logger"
)

type seedSpec struct {
	Entry  map[string]any    `json:"entry"`
	Env    map[string]string `json:"env"`
	Enable bool              `json:"enable"`
}

var log = logger.New("ext-seed")

func fatal(msg string, args ...any) {
	log.Error(msg, args...)
	os.Exit(1)
}

func main() {
	target := os.Getenv("SUPERVISOR_GRPC")
	if target == "" {
		target = "supervisor:50056"
	}
	seedFile := os.Getenv("SEED_FILE")
	if seedFile == "" {
		fatal("SEED_FILE not set")
	}

	raw, err := os.ReadFile(seedFile)
	if err != nil {
		fatal("read seed file", "err", err)
	}
	var spec seedSpec
	if err := json.Unmarshal(raw, &spec); err != nil {
		fatal("parse seed file", "err", err)
	}
	name, _ := spec.Entry["name"].(string)
	if name == "" {
		fatal("entry.name missing")
	}

	// env 값의 ${VAR} 를 ext-seed 환경에서 치환(비밀=운영자 .env, JSON 커밋 금지).
	for k, v := range spec.Env {
		if len(v) > 3 && v[0] == '$' && v[1] == '{' && v[len(v)-1] == '}' {
			resolved := os.Getenv(v[2 : len(v)-1])
			if resolved == "" {
				fatal("seed env var unresolved", "key", k, "ref", v)
			}
			spec.Env[k] = resolved
		}
	}

	conn, err := grpc.NewClient(target, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		fatal("dial supervisor", "target", target, "err", err)
	}
	defer conn.Close()
	cli := pb.NewSupervisorServiceClient(conn)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	// 1. AddCatalogEntry (이미 있으면 ALREADY_EXISTS — 멱등 재seed 허용).
	entryStruct, err := structpb.NewStruct(spec.Entry)
	if err != nil {
		fatal("entry to struct", "err", err)
	}
	_, err = cli.AddCatalogEntry(ctx, &pb.AddCatalogEntryRequest{Entry: entryStruct})
	switch status.Code(err) {
	case codes.OK:
		log.Info("AddCatalogEntry OK", "name", name)
	case codes.AlreadyExists:
		log.Info("AddCatalogEntry already exists (skip)", "name", name)
	default:
		fatal("AddCatalogEntry", "err", err)
	}

	// 2. Provision (env 전체 셋).
	res, err := cli.Provision(ctx, &pb.ProvisionRequest{Name: name, Env: spec.Env})
	if err != nil {
		fatal("Provision", "err", err)
	}
	log.Info("Provision", "name", name, "state", res.GetState().String(),
		"config_version", res.GetConfigVersion(), "msg", res.GetValidationMsg())
	if res.GetState() != pb.ExtensionState_VALIDATED {
		fatal("Provision not validated — aborting enable", "state", res.GetState().String())
	}

	// 3. Enable.
	if spec.Enable {
		if _, err := cli.Enable(ctx, &pb.NameRequest{Name: name}); err != nil {
			fatal("Enable", "err", err)
		}
		log.Info("Enable OK (command accepted — RUNNING observed async via sys:extensions)", "name", name)
	}
	log.Info("seed done", "name", name)
}
