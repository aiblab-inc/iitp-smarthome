# syntax=docker/dockerfile:1
# build context = repo 루트. omnihub-shared(py) 먼저 설치 → ext-tools workspace 의존 충족.
FROM python:3.11-slim
ENV PYTHONUNBUFFERED=1 PYTHONDONTWRITEBYTECODE=1
WORKDIR /app
COPY packages/shared-py /app/packages/shared-py
RUN --mount=type=cache,target=/root/.cache/pip pip install /app/packages/shared-py
COPY services/ext-tools /app/services/ext-tools
RUN --mount=type=cache,target=/root/.cache/pip pip install /app/services/ext-tools
RUN useradd -u 10001 -m app
USER app
WORKDIR /app/services/ext-tools
EXPOSE 50054
ENTRYPOINT ["python", "main.py"]
