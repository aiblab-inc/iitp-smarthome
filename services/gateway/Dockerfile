# syntax=docker/dockerfile:1
# build context = repo 루트 (monorepo: go.mod + packages 공유)
FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY packages ./packages
COPY services ./services
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -o /out/gateway ./services/gateway

FROM alpine:3.20
RUN adduser -D -u 10001 app
WORKDIR /app
COPY --from=build /out/gateway /app/gateway
# SQLite 데이터 디렉터리 — named volume(gateway-data)이 최초 생성 시 이 소유권을 상속(비루트 쓰기 보장)
RUN mkdir -p /data && chown app:app /data
USER app
EXPOSE 8080 50051
HEALTHCHECK --interval=30s --timeout=3s --start-period=10s --retries=3 \
  CMD wget -qO- http://127.0.0.1:8080/health || exit 1
ENTRYPOINT ["/app/gateway"]
