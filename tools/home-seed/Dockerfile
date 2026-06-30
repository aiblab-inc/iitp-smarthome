# syntax=docker/dockerfile:1
# build context = repo 루트 (monorepo: go.mod + packages 공유)
FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY packages ./packages
COPY tools ./tools
COPY services ./services
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -o /out/home-seed ./tools/home-seed

FROM alpine:3.20
RUN adduser -D -u 10001 app
COPY --from=build /out/home-seed /home-seed
USER app
ENTRYPOINT ["/home-seed"]
