# build context = repo 루트. omnihub-shared(py) 먼저 설치 → ext-tools workspace 의존 충족.
FROM python:3.11-slim
WORKDIR /app
COPY packages/shared-py /app/packages/shared-py
RUN pip install --no-cache-dir /app/packages/shared-py
COPY services/ext-tools /app/services/ext-tools
RUN pip install --no-cache-dir /app/services/ext-tools
WORKDIR /app/services/ext-tools
ENTRYPOINT ["python", "main.py"]
