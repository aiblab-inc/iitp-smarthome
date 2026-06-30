# syntax=docker/dockerfile:1
FROM node:22-slim
ENV NODE_ENV=production
WORKDIR /app

COPY package.json .
RUN npm install --omit=dev

COPY index.js .

ENV DATA_DIR=/data
ENV HTTP_PORT=5600
ENV MATTER_SIM_SPACES=all

# /data(sim-data named volume) — node 유저 소유권 상속
RUN mkdir -p /data && chown -R node:node /data
USER node

VOLUME /data
EXPOSE 5600

# Matter UDP 포트 범위: 거실(5540-5543) 안방(5544-5547) 주방(5548-5549) 현관(5550-5552) 욕실(5553-5554)
EXPOSE 5540-5554/udp

HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
  CMD node -e "fetch('http://127.0.0.1:5600/devices').then(r=>process.exit(r.ok?0:1)).catch(()=>process.exit(1))"

CMD ["node", "index.js"]
