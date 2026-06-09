FROM node:22-slim
WORKDIR /app

COPY package.json .
RUN npm install --omit=dev

COPY index.js .

ENV DATA_DIR=/data
ENV HTTP_PORT=5600
ENV MATTER_SIM_SPACES=all

VOLUME /data
EXPOSE 5600

# Matter UDP 포트 범위: 거실(5540-5543) 안방(5544-5547) 주방(5548-5549) 현관(5550-5552) 욕실(5553-5554)
EXPOSE 5540-5554/udp

CMD ["node", "index.js"]
