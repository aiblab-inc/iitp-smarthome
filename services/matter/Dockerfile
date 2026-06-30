# syntax=docker/dockerfile:1
# build context = repo 루트. matter 는 file:../../packages/shared-js 의존 +
# 런타임에 ../../packages/proto 의 .proto 를 로드하므로 repo 레이아웃을 복제한다.
FROM node:22-slim
ENV NODE_ENV=production
WORKDIR /app
COPY packages/shared-js /app/packages/shared-js
# shared-js(file: 의존)의 자체 deps(pino)를 in-place 설치 — logger.js require('pino') 해소
RUN cd /app/packages/shared-js && npm install --omit=dev
COPY packages/proto /app/packages/proto
COPY services/matter/package.json /app/services/matter/package.json
WORKDIR /app/services/matter
RUN npm install --omit=dev
COPY services/matter /app/services/matter
# matter 저장소 디렉터리(OMNIHUB_VAR_DIR=/data, matter-data named volume) — node 유저 소유권 상속
RUN mkdir -p /data && chown -R node:node /data
USER node
EXPOSE 50053
ENTRYPOINT ["node", "entry.js"]
