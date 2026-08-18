# syntax=docker/dockerfile:1
# build context = repo 루트. omnihub-shared(py) 먼저 설치 → agent 의 workspace 의존 충족.
# (생성 proto _pb2.py 는 아래 protogen 스테이지가 만든다 — 호스트 생성물에 비의존)
# ── proto 생성 스테이지 ────────────────────────────────────────────────────────
# 생성 스텁(_pb2.py)은 git 미추적이라 호스트 상태에 의존하면 안 된다(빈 컨텍스트로 빌드가
# 조용히 성공한 뒤 런타임 ImportError 크래시 루프). 이미지가 스스로 생성해 정합을 보장한다.
# ⚠️ grpcio-tools 핀은 packages/shared-py/pyproject.toml 과 동일하게 유지(스텁-런타임 스큐 방지).
FROM python:3.11-slim AS protogen
WORKDIR /gen
RUN --mount=type=cache,target=/root/.cache/pip pip install "grpcio-tools>=1.81.0"
COPY packages/proto /gen/proto
RUN mkdir -p /gen/out && python -m grpc_tools.protoc --proto_path=/gen/proto \
    --python_out=/gen/out --grpc_python_out=/gen/out \
    agent.proto events.proto ext-tools.proto gateway.proto matter.proto relay.proto supervisor.proto types.proto

FROM python:3.11-slim
ENV PYTHONUNBUFFERED=1 PYTHONDONTWRITEBYTECODE=1
WORKDIR /app
COPY packages/shared-py /app/packages/shared-py
# 생성 스텁 주입 — shared-py 설치(휠 빌드) 전에 넣어야 패키지에 포함된다.
COPY --from=protogen /gen/out/ /app/packages/shared-py/omnihub_shared/proto/
RUN --mount=type=cache,target=/root/.cache/pip pip install /app/packages/shared-py
# device_type canon(D25 §25.4) — core.py 가 ../../packages/device-canon/device-types.json 로 로드.
# 미포함 시 런타임에 silently {} 로 degrade(en/ko 소비 무력화) → 반드시 COPY.
COPY packages/device-canon /app/packages/device-canon
COPY services/agent /app/services/agent
RUN --mount=type=cache,target=/root/.cache/pip pip install /app/services/agent
# 비루트 + agent-data(named volume, /tmp/omnihub) 소유권 상속용 chown
RUN useradd -u 10001 -m app && mkdir -p /tmp/omnihub && chown app:app /tmp/omnihub
USER app
WORKDIR /app/services/agent
EXPOSE 50052
ENTRYPOINT ["python", "main.py"]
