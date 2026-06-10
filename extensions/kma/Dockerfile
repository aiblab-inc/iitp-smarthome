# build context = repo 루트. omnihub-shared(py) 먼저 설치 → kma workspace 의존 충족.
# config.yaml / data(kma_grid.csv) 는 COPY extensions/kma 에 포함된다.
FROM python:3.11-slim
WORKDIR /app
COPY packages/shared-py /app/packages/shared-py
RUN pip install --no-cache-dir /app/packages/shared-py
COPY extensions/kma /app/extensions/kma
RUN pip install --no-cache-dir /app/extensions/kma
WORKDIR /app/extensions/kma
ENTRYPOINT ["python", "main.py"]
