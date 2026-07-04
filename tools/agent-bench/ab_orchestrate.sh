#!/bin/zsh
# 모델×언어 A/B 벤치 오케스트레이터 (plan-agent-prompt-tuning §P12 전수 벤치 하네스).
# 런별: agent env 교체 재기동 → warmup 대기(모델 스왑 로드 포함) → ab_run.py 표준 발화
# 3종 + 행동 자동판정 → metric.stage 집계 저장. 종료 시 agent 기본값 원복.
#
# 실행: zsh tools/agent-bench/ab_orchestrate.sh   (결과 = tools/agent-bench/ab_results/)
# 모델·언어 매트릭스는 아래 MODELS/LANGS 수정. TEMP 는 런마다 +1 — setpoint 실반영 판정용.
set -u
cd "$(dirname "$0")/../.."
HERE="tools/agent-bench"
DRIVER="${DRIVER:-ab_run.py}"        # ab_run.py=표준 3발화 | ph_run.py=약국 ext E2E
OUT="${OUT:-$HERE/ab_results}"       # 드라이버별로 분리 권장 (예: OUT=$HERE/ph_results)
mkdir -p "$OUT"

# env 오버라이드(공백 구분) — ${=VAR:-"…"} 는 인용 기본값을 분리하지 않아(zsh) 2단계로 확장
_models="${MODELS_STR:-gemma4:26b-mlx qwen3.6:27b-mlx qwen3.5:9b-mlx gemma4:e2b-mlx}"
_langs="${LANGS_STR:-ko en}"
MODELS=(${=_models})
LANGS=(${=_langs})
TEMP=21
RUN=0
TOTAL=$(( ${#MODELS[@]} * ${#LANGS[@]} ))

for m in "${MODELS[@]}"; do
  for l in "${LANGS[@]}"; do
    RUN=$((RUN+1))
    tag="$(echo $m | tr ':/' '__')-$l"
    echo "=== RUN $RUN/$TOTAL: model=$m lang=$l temp=$TEMP ==="
    LLM_MODEL="$m" LLM_PROMPT_LANG="$l" AGENT_METRICS=1 LOG_LEVEL=debug \
      LLM_WARMUP_ATTEMPTS=50 docker compose up -d agent >/dev/null 2>&1

    # warmup_ok 대기 (모델 스왑 로드 포함, 최대 360s)
    ok=""
    for i in $(seq 1 72); do
      sleep 5
      if docker logs nextomnihome-agent-1 2>&1 | grep -q "llm.warmup_ok"; then
        ok=1; break
      fi
    done
    if [ -z "$ok" ]; then
      echo "WARMUP_TIMEOUT model=$m lang=$l" | tee "$OUT/$tag.result"
      TEMP=$((TEMP+1)); continue
    fi

    T0=$(date -u +%Y-%m-%dT%H:%M:%SZ)
    docker exec -i -e BENCH_TEMP="$TEMP" -w /app/services/agent nextomnihome-agent-1 \
      python - < "$HERE/$DRIVER" > "$OUT/$tag.result" 2>&1
    docker logs nextomnihome-agent-1 --since "$T0" 2>&1 | \
      .venv/bin/python3 "$HERE/bench.py" > "$OUT/$tag.stage" 2>&1
    # 후처리 판정용 원시 라인(요청별 도구 실행·가드) — L4 단일-콜 판정 등에 사용
    docker logs nextomnihome-agent-1 --since "$T0" 2>&1 | \
      grep -E 'metric\.stage|control_device executed|tool_loop_guard|authz_denied' \
      > "$OUT/$tag.rawlog" 2>/dev/null || true
    echo "--- $tag done: $(grep -c RESULT "$OUT/$tag.result" || true) result line(s)"
    TEMP=$((TEMP+1))
  done
done

# 기본값 원복 (ko·계측 off·기본 모델)
docker compose up -d agent >/dev/null 2>&1
echo "ALL_DONE"
