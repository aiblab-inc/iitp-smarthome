#!/usr/bin/env bash
# OmniHub 로컬 개발 기동/종료 스크립트
#
# 사용법:
#   ./dev.sh up        4개 서비스(gateway/matter/scheduler/agent) 백그라운드 기동
#   ./dev.sh down      기동한 서비스 전부 종료
#   ./dev.sh restart   down 후 up
#   ./dev.sh status    실행 상태 점검
#   ./dev.sh logs [svc] 로그 tail (svc 미지정 시 전체)
#
# 전제: redis(6379) · ollama(11434, gemma4:latest) 가 떠 있어야 한다.
#       redis 가 없으면 이 스크립트가 자동 기동한다. ollama 는 점검만 한다.
#
# gRPC 트랜스포트: 미설정 시 UDS(기본). 루프백 TCP 로 띄우려면 기동 전 export 한다
# (env 가 4개 서비스 전부에 상속되어 bind/dial 이 일치해야 함):
#   export OMNIHUB_GATEWAY_GRPC=127.0.0.1:50553
#   export OMNIHUB_AGENT_GRPC=127.0.0.1:50551
#   export OMNIHUB_MATTER_GRPC=127.0.0.1:50552
#   ./dev.sh up
set -euo pipefail

ROOT="$(cd "$(dirname "$0")" && pwd)"
cd "$ROOT"

LOG_DIR="$ROOT/logs"          # .gitignore: logs/ 무시됨
mkdir -p "$LOG_DIR"

# 서비스 기동 순서 (의존: agent→gateway/matter 소켓, scheduler→agent 소켓)
SERVICES=(gateway matter agent scheduler)

# ── 색상 ──────────────────────────────────────────────────────────────────────
if [[ -t 1 ]]; then G=$'\e[32m'; R=$'\e[31m'; Y=$'\e[33m'; B=$'\e[1m'; N=$'\e[0m'; else G= R= Y= B= N=; fi
ok()   { echo "  ${G}✓${N} $*"; }
warn() { echo "  ${Y}!${N} $*"; }
err()  { echo "  ${R}✘${N} $*"; }

pidfile() { echo "$LOG_DIR/$1.pid"; }
logfile() { echo "$LOG_DIR/$1.log"; }

is_running() {  # is_running <name> → pid 살아있으면 0
  local f; f="$(pidfile "$1")"
  [[ -f "$f" ]] && kill -0 "$(cat "$f")" 2>/dev/null
}

# 서비스별 기동 커맨드. (cwd 와 env 가 서비스마다 다르므로 케이스로 분리)
launch() {
  local name="$1"
  case "$name" in
    gateway)
      # gateway 는 ./debug.html 을 cwd 기준으로 서빙하므로 services/gateway 에서 실행.
      # launch 는 이미 ( ) 서브셸 안에서 호출되므로 여기서 중첩 서브셸을 쓰면
      # exec 가 안쪽만 대체해 pid 추적이 깨진다. cd 후 곧바로 exec 한다.
      cd "$ROOT/services/gateway"
      MOCK_AUTH=true exec ./gateway ;;
    matter)
      exec node "$ROOT/services/matter/entry.js" ;;
    scheduler)
      exec "$ROOT/scheduler" ;;
    agent)
      exec "$ROOT/.venv/bin/python3" "$ROOT/services/agent/main.py" ;;
    *) err "알 수 없는 서비스: $name"; return 1 ;;
  esac
}

start_one() {
  local name="$1"
  if is_running "$name"; then
    warn "$name 이미 실행 중 (pid $(cat "$(pidfile "$name")"))"
    return
  fi
  ( launch "$name" ) >"$(logfile "$name")" 2>&1 &
  echo $! >"$(pidfile "$name")"
  ok "$name 기동 (pid $!) → logs/$name.log"
}

stop_one() {
  local name="$1" f; f="$(pidfile "$name")"
  if ! is_running "$name"; then
    warn "$name 실행 중 아님"
    rm -f "$f"
    return
  fi
  local pid; pid="$(cat "$f")"
  kill "$pid" 2>/dev/null || true
  for _ in 1 2 3 4 5 6 7 8 9 10; do kill -0 "$pid" 2>/dev/null || break; sleep 0.3; done
  kill -9 "$pid" 2>/dev/null || true
  rm -f "$f"
  ok "$name 종료 (pid $pid)"
}

# ── 전제 인프라 점검 ──────────────────────────────────────────────────────────
check_redis() {
  if redis-cli -h 127.0.0.1 -p 6379 ping >/dev/null 2>&1; then
    ok "redis 6379 OK"
  else
    warn "redis 미기동 → 자동 기동"
    if ! command -v redis-server >/dev/null 2>&1; then
      err "redis-server 없음 (brew install redis)"; return 1
    fi
    ( exec redis-server --port 6379 --save "" --appendonly no \
        --maxmemory 256mb --maxmemory-policy allkeys-lru ) >"$(logfile redis)" 2>&1 &
    echo $! >"$(pidfile redis)"
    sleep 0.5
    redis-cli -h 127.0.0.1 -p 6379 ping >/dev/null 2>&1 && ok "redis 기동 (pid $(cat "$(pidfile redis)"))" || { err "redis 기동 실패"; return 1; }
  fi
}

check_ollama() {
  local tags
  if ! tags="$(curl -s --max-time 3 http://127.0.0.1:11434/api/tags 2>/dev/null)"; then
    warn "ollama(11434) 응답 없음 → agent LLM 호출 실패함. 'ollama serve' 필요"
    return
  fi
  if echo "$tags" | grep -q 'gemma4'; then
    ok "ollama OK (gemma4:latest 보유)"
  else
    warn "ollama 는 떴으나 gemma4:latest 없음 → 'ollama pull gemma4:latest'"
  fi
}

# ── gateway health 폴링 ───────────────────────────────────────────────────────
wait_health() {
  printf "  gateway /health 대기"
  for _ in $(seq 1 20); do
    if [[ "$(curl -s -o /dev/null -w '%{http_code}' --max-time 2 http://localhost:8080/health 2>/dev/null)" == "200" ]]; then
      echo " → ${G}200 OK${N}"; return 0
    fi
    printf "."; sleep 0.5
  done
  echo " → ${R}응답 없음${N} (logs/gateway.log 확인)"
  return 1
}

# ── 커맨드 ────────────────────────────────────────────────────────────────────
require_service() {
  local s
  for s in "${SERVICES[@]}"; do [[ "$s" == "$1" ]] && return 0; done
  err "알 수 없는 서비스: $1  (가능: ${SERVICES[*]})"; exit 1
}

cmd_up() {
  local svc="${1:-}"
  if [[ -n "$svc" ]]; then
    require_service "$svc"
    echo "${B}■ ${svc} 기동${N}"; start_one "$svc"
    [[ "$svc" == gateway ]] && { echo "${B}■ 헬스 체크${N}"; wait_health || true; }
    return 0
  fi
  echo "${B}■ 인프라 점검${N}"
  check_redis
  check_ollama
  echo "${B}■ 서비스 기동${N}"
  start_one gateway
  start_one matter
  sleep 1                         # gateway/matter 소켓 바인딩 여유
  start_one agent
  sleep 1                         # agent gRPC 소켓 바인딩 여유 (scheduler 가 의존)
  start_one scheduler
  echo "${B}■ 헬스 체크${N}"
  wait_health || true
  echo
  echo "  Debug UI : ${B}http://localhost:8080/debug${N}"
  echo "  로그 보기: ./dev.sh logs   |  종료: ./dev.sh down"
}

cmd_down() {
  local svc="${1:-}"
  if [[ -n "$svc" ]]; then
    require_service "$svc"
    echo "${B}■ ${svc} 종료${N}"; stop_one "$svc"
    return 0
  fi
  echo "${B}■ 서비스 종료${N}"
  # 역순 종료 (agent 먼저)
  for ((i=${#SERVICES[@]}-1; i>=0; i--)); do stop_one "${SERVICES[$i]}"; done
  # 스크립트가 띄운 redis 만 종료 (외부 redis 는 건드리지 않음)
  is_running redis && stop_one redis || true
}

cmd_status() {
  echo "${B}■ 상태${N}"
  # redis 는 외부에서 띄웠을 수 있으므로 pidfile 대신 ping 으로 판정
  if redis-cli -h 127.0.0.1 -p 6379 ping >/dev/null 2>&1; then ok "redis 6379 OK"; else err "redis 정지"; fi
  for s in "${SERVICES[@]}"; do
    if is_running "$s"; then ok "$s 실행 중 (pid $(cat "$(pidfile "$s")"))"; else err "$s 정지"; fi
  done
  local code; code="$(curl -s -o /dev/null -w '%{http_code}' --max-time 2 http://localhost:8080/health 2>/dev/null || echo 000)"
  [[ "$code" == "200" ]] && ok "gateway /health → 200" || err "gateway /health → $code"
  echo "  소켓:"; ls -1 /tmp/omnihub/ /var/run/omnihub/ 2>/dev/null | sed 's/^/    /' || true
}

cmd_logs() {
  local svc="${1:-}"
  if [[ -n "$svc" ]]; then
    tail -f "$(logfile "$svc")"
  else
    tail -f "$LOG_DIR"/*.log
  fi
}

cmd_restart() {
  local svc="${1:-}"
  if [[ -n "$svc" ]]; then
    require_service "$svc"
    # gateway 를 건드리지 않으면 debug.html 의 WebSocket 연결이 유지된다.
    echo "${B}■ ${svc} 재기동${N}"
    stop_one "$svc"; start_one "$svc"
    [[ "$svc" == gateway ]] && { echo "${B}■ 헬스 체크${N}"; wait_health || true; }
    return 0
  fi
  cmd_down; echo; cmd_up
}

case "${1:-up}" in
  up)      cmd_up "${2:-}" ;;
  down)    cmd_down "${2:-}" ;;
  restart) cmd_restart "${2:-}" ;;
  status)  cmd_status ;;
  logs)    cmd_logs "${2:-}" ;;
  *)
    echo "사용법: $0 {up|down|restart} [svc] | status | logs [svc]"
    echo "  svc: ${SERVICES[*]}"
    echo "  예: $0 restart matter   # gateway 유지 → debug.html WS 안 끊김"
    exit 1 ;;
esac
