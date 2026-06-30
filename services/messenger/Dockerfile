# syntax=docker/dockerfile:1
# build context = repo 루트. omnihub-shared(py) 먼저 설치 → messenger workspace 의존 충족.
# 단일 이미지 — compose 가 command 로 provider(telegram_bot/discord_bot) 분기.
FROM python:3.11-slim
ENV PYTHONUNBUFFERED=1 PYTHONDONTWRITEBYTECODE=1
WORKDIR /app
COPY packages/shared-py /app/packages/shared-py
RUN --mount=type=cache,target=/root/.cache/pip pip install /app/packages/shared-py
COPY services/messenger /app/services/messenger
RUN --mount=type=cache,target=/root/.cache/pip pip install /app/services/messenger
RUN useradd -u 10001 -m app
USER app
WORKDIR /app/services/messenger
# 기본 telegram provider — discord 서비스는 compose command 로 오버라이드
CMD ["python", "telegram_bot/main.py"]
