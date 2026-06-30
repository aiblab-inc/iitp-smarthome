# syntax=docker/dockerfile:1
# build context = repo 루트. omnihub-shared(py) 먼저 설치 → kma workspace 의존 충족.
# config.yaml / data(kma_grid.csv) 는 COPY extensions/kma 에 포함된다.
FROM python:3.11-slim
ENV PYTHONUNBUFFERED=1 PYTHONDONTWRITEBYTECODE=1
WORKDIR /app
COPY packages/shared-py /app/packages/shared-py
RUN --mount=type=cache,target=/root/.cache/pip pip install /app/packages/shared-py
COPY extensions/kma /app/extensions/kma
RUN --mount=type=cache,target=/root/.cache/pip pip install /app/extensions/kma
RUN useradd -u 10001 -m app
USER app
WORKDIR /app/extensions/kma
ENTRYPOINT ["python", "main.py"]
