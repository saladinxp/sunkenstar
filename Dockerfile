# 沉星（SunkenStar）的 Docker 镜像：先编译，再把单个程序文件放进不带 shell 的最小镜像。
#   docker build -t sunkenstar .
#   docker run -d -p 127.0.0.1:8080:8080 -v sunkenstar-data:/data sunkenstar

FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
ARG COMMIT=none
ARG DATE=unknown
# 在线升级的公钥和更新源。容器里不会原地替换程序，但后台会提示有新版本
ARG SUNKENSTAR_UPDATE_PUBKEY=
ARG SUNKENSTAR_UPDATE_FEED=
# GOGC 和 -p 2 让编译少占内存：默认要 2 GB 多，小 VPS 上会被系统杀掉（signal: killed）；这样 2 GB 能编译完，只是慢一点
RUN CGO_ENABLED=0 GOGC=50 go build -p 2 -trimpath \
      -ldflags "-s -w -X sunkenstar/internal/version.Version=${VERSION} -X sunkenstar/internal/version.Commit=${COMMIT} -X sunkenstar/internal/version.Date=${DATE} -X sunkenstar/internal/update.PublicKey=${SUNKENSTAR_UPDATE_PUBKEY} -X sunkenstar/internal/update.DefaultFeed=${SUNKENSTAR_UPDATE_FEED}" \
      -o /out/sunkenstar ./cmd/sunkenstar \
 && mkdir -p /out/data

FROM gcr.io/distroless/static-debian12:nonroot
LABEL org.opencontainers.image.title="SunkenStar" \
      org.opencontainers.image.licenses="AGPL-3.0-only"
COPY LICENSE THIRD_PARTY_NOTICES.txt /licenses/
COPY --from=build /out/sunkenstar /usr/local/bin/sunkenstar
COPY --from=build --chown=nonroot:nonroot /out/data /data
# 容器里的程序跟着镜像走，后台只提示新版本，升级时拉新镜像
ENV SUNKENSTAR_ADDR=:8080 \
    SUNKENSTAR_DATA_DIR=/data \
    SUNKENSTAR_UPDATE=notify
EXPOSE 8080
VOLUME ["/data"]
USER nonroot
HEALTHCHECK --interval=30s --timeout=5s --start-period=15s --retries=3 CMD ["/usr/local/bin/sunkenstar", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/sunkenstar"]
CMD ["serve"]
