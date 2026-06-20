# build context = repo 루트. omnihub-shared(py) 먼저 설치 → agent 의 workspace 의존 충족.
# (생성 proto _pb2.py 는 빌드 컨텍스트의 packages/shared-py 에 존재 — COPY 로 포함)
FROM python:3.11-slim
WORKDIR /app
COPY packages/shared-py /app/packages/shared-py
RUN pip install --no-cache-dir /app/packages/shared-py
# device_type canon(D25 §25.4) — core.py 가 ../../packages/device-canon/device-types.json 로 로드.
# 미포함 시 런타임에 silently {} 로 degrade(en/ko 소비 무력화) → 반드시 COPY.
COPY packages/device-canon /app/packages/device-canon
COPY services/agent /app/services/agent
RUN pip install --no-cache-dir /app/services/agent
WORKDIR /app/services/agent
ENTRYPOINT ["python", "main.py"]
