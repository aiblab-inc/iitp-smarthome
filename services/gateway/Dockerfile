# build context = repo 루트 (monorepo: go.mod + packages 공유)
FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY packages ./packages
COPY services ./services
RUN CGO_ENABLED=0 go build -trimpath -o /out/gateway ./services/gateway

FROM alpine:3.20
WORKDIR /app
COPY --from=build /out/gateway /app/gateway
COPY services/gateway/debug.html /app/debug.html
EXPOSE 8080
ENTRYPOINT ["/app/gateway"]
