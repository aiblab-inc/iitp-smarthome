#!/usr/bin/env bash
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "$0")" && pwd)"
PROTO_DIR="$REPO_ROOT/packages/proto"
GO_OUT_DIR="$REPO_ROOT"
GO_MODULE="github.com/aiblab/govproject/iitp-smarthome/nextomnihome"
PY_OUT_DIR="$REPO_ROOT/packages/shared-py/omnihub_shared/proto"

# ── 의존 도구 확인 ─────────────────────────────────────────────────────────────
check_cmd() {
  if ! command -v "$1" &>/dev/null; then
    echo "[ERROR] '$1' 가 설치되어 있지 않습니다." >&2
    echo "        설치 방법: $2" >&2
    exit 1
  fi
}

check_cmd protoc          "brew install protobuf"
check_cmd protoc-gen-go   "go install google.golang.org/protobuf/cmd/protoc-gen-go@latest"
check_cmd protoc-gen-go-grpc "go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@latest"

# Python 해석 — 워크트리마다 .venv 가 있으리라 가정하지 않는다(git worktree 는 .venv 미상속:
# 과거 이 폴백이 시스템 python3 로 떨어져 grpc_tools 부재 → Go 생성 전에 스크립트 전체가 중단됐다).
#   1) 이 체크아웃의 .venv  2) uv(프로젝트 환경 자동 동기)  3) 시스템 python3
PYTHON=("${REPO_ROOT}/.venv/bin/python3")
if [[ ! -x "${PYTHON[0]}" ]]; then
  if command -v uv &>/dev/null; then
    PYTHON=(uv run --project "$REPO_ROOT" python)
  else
    PYTHON=(python3)
  fi
fi

if ! "${PYTHON[@]}" -c "import grpc_tools.protoc" 2>/dev/null; then
  echo "[ERROR] grpcio-tools 가 설치되어 있지 않습니다." >&2
  echo "        설치 방법: uv sync  (또는 uv pip install grpcio-tools)" >&2
  exit 1
fi

# ── Go 생성 ────────────────────────────────────────────────────────────────────
PROTOS=(agent.proto events.proto ext-tools.proto gateway.proto matter.proto relay.proto supervisor.proto types.proto)

# 출력 서브디렉토리 사전 생성
for dir in agent events exttools gateway matter relay supervisor types; do
  mkdir -p "$PROTO_DIR/$dir"
done

echo "[go]  protoc 실행 중..."
protoc \
  --proto_path="$PROTO_DIR" \
  --go_out="$GO_OUT_DIR" \
  --go_opt=module="$GO_MODULE" \
  --go-grpc_out="$GO_OUT_DIR" \
  --go-grpc_opt=module="$GO_MODULE" \
  "${PROTOS[@]/#/$PROTO_DIR/}"
echo "[go]  완료"

# ── Python 생성 ────────────────────────────────────────────────────────────────
mkdir -p "$PY_OUT_DIR"

echo "[py]  grpc_tools.protoc 실행 중..."
"${PYTHON[@]}" -m grpc_tools.protoc \
  --proto_path="$PROTO_DIR" \
  --python_out="$PY_OUT_DIR" \
  --grpc_python_out="$PY_OUT_DIR" \
  "${PROTOS[@]}"
echo "[py]  완료"

# __init__.py 보장
touch "$PY_OUT_DIR/__init__.py"

echo ""
echo "Proto 생성 완료."
