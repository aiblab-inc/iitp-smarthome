# syntax=docker/dockerfile:1
# OmniHub 프론트(web + wallpad) 단일 nginx 이미지 — build context = repo 루트.
# 단일 nginx 가 web(/) + wallpad(/wallpad/) 동봉(현 토폴로지 유지, deploy/web/nginx.conf 내장).
# web 은 @aiblab/auth-browser-sdk(GitLab 사설 레지스트리) 의존 → .npmrc 를 BuildKit secret 로 주입
# (이미지·레이어에 미잔존). lockfile 없음(규격) → npm install. @omnihub/ui 는 워크스페이스 소스 직접 소비.
#
# 빌드:  docker build -f deploy/web/Dockerfile --secret id=npmrc,src=.npmrc -t omnihub-web .
# (compose 는 web 서비스 build.secrets 로 자동 주입)

FROM node:22-slim AS build
WORKDIR /app
# 1) 워크스페이스 매니페스트 + file:/워크스페이스 의존 소스(packages) 먼저 복사 → 의존 설치 레이어 캐시.
#    matter 의 file:../../packages/shared-js 해소 위해 packages 전체 복사. 워크스페이스 멤버 매니페스트는
#    전부 있어야 npm 이 그래프를 구성하므로 mobile/matter/matter-sim 매니페스트도 포함.
COPY package.json ./
COPY packages ./packages
COPY frontend/web/package.json frontend/web/
COPY frontend/wallpad/package.json frontend/wallpad/
COPY frontend/mobile/package.json frontend/mobile/
COPY services/matter/package.json services/matter/
COPY tools/matter-sim/package.json tools/matter-sim/
RUN --mount=type=secret,id=npmrc,target=/app/.npmrc \
    --mount=type=cache,target=/root/.npm \
    npm install
# 2) 프론트 소스 복사 후 web·wallpad 빌드(@omnihub/ui 는 packages 로 이미 복사됨).
COPY frontend/web frontend/web
COPY frontend/wallpad frontend/wallpad
RUN npm run build -w frontend/web && npm run build -w frontend/wallpad

FROM nginx:alpine
# SPA 폴백 + /wallpad/ + /assets/ 라우팅(정본 = deploy/web/nginx.conf).
COPY deploy/web/nginx.conf /etc/nginx/conf.d/default.conf
# web dist=루트 / wallpad dist=비중첩 경로(nginx root=/usr/share/nginx/wp, base=/wallpad/) — 바인드마운트 토폴로지 동형.
COPY --from=build /app/frontend/web/dist /usr/share/nginx/html
COPY --from=build /app/frontend/wallpad/dist /usr/share/nginx/wp/wallpad
EXPOSE 80
