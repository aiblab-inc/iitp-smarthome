#!/bin/bash
# agent-충실판 5모델 비교 — 워밍업 후 run_eval_agent.py 실행, 결과 JSON 저장
set -u
cd "$(dirname "$0")/.."
PY=.venv/bin/python3
URL="http://localhost:11434"
MODELS="gemma4:26b-mlx gemma4:latest qwen3.6:27b-mlx qwen3.5:9b-mlx gpt-oss:20b"
mkdir -p eval/results_agent

for m in $MODELS; do
  safe=$(echo "$m" | tr '/:' '__')
  echo "================================================================"
  echo "### WARMUP: $m  ($(date '+%H:%M:%S'))"
  curl -s --max-time 600 "$URL/v1/chat/completions" -H 'Content-Type: application/json' \
    -d "{\"model\":\"$m\",\"messages\":[{\"role\":\"user\",\"content\":\"hi\"}],\"stream\":false,\"keep_alive\":\"10m\"}" >/dev/null
  echo "### RUN: $m  ($(date '+%H:%M:%S'))"
  "$PY" eval/run_eval_agent.py --model "$m" --url "$URL" --output "eval/results_agent/$safe.json" 2>&1 | tail -24
  echo ""
done
echo "================================================================"
echo "### ALL DONE ($(date '+%H:%M:%S'))"
