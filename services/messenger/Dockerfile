# build context = repo 루트. omnihub-shared(py) 먼저 설치 → messenger workspace 의존 충족.
# 단일 이미지 — compose 가 command 로 provider(telegram_bot/discord_bot) 분기.
FROM python:3.11-slim
WORKDIR /app
COPY packages/shared-py /app/packages/shared-py
RUN pip install --no-cache-dir /app/packages/shared-py
COPY services/messenger /app/services/messenger
RUN pip install --no-cache-dir /app/services/messenger
WORKDIR /app/services/messenger
# 기본 telegram provider — discord 서비스는 compose command 로 오버라이드
CMD ["python", "telegram_bot/main.py"]
