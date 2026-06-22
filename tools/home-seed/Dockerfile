# build context = repo 루트 (monorepo: go.mod + packages 공유)
FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY packages ./packages
COPY tools ./tools
COPY services ./services
RUN CGO_ENABLED=0 go build -trimpath -o /out/home-seed ./tools/home-seed

FROM alpine:3.20
COPY --from=build /out/home-seed /home-seed
ENTRYPOINT ["/home-seed"]
