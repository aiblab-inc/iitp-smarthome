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

# 프로젝트 루트 venv의 Python 우선 사용
PYTHON="${REPO_ROOT}/.venv/bin/python3"
if [[ ! -x "$PYTHON" ]]; then
  PYTHON="python3"
fi

if ! "$PYTHON" -c "import grpc_tools.protoc" 2>/dev/null; then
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
"$PYTHON" -m grpc_tools.protoc \
  --proto_path="$PROTO_DIR" \
  --python_out="$PY_OUT_DIR" \
  --grpc_python_out="$PY_OUT_DIR" \
  "${PROTOS[@]}"
echo "[py]  완료"

# __init__.py 보장
touch "$PY_OUT_DIR/__init__.py"

echo ""
echo "Proto 생성 완료."
