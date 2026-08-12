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
RUN CGO_ENABLED=0 go build -trimpath \
      -ldflags "-s -w -X sunkenstar/internal/version.Version=${VERSION} -X sunkenstar/internal/version.Commit=${COMMIT} -X sunkenstar/internal/version.Date=${DATE}" \
      -o /out/sunkenstar ./cmd/sunkenstar \
 && mkdir -p /out/data

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/sunkenstar /usr/local/bin/sunkenstar
COPY --from=build --chown=nonroot:nonroot /out/data /data
ENV SUNKENSTAR_ADDR=:8080 \
    SUNKENSTAR_DATA_DIR=/data
EXPOSE 8080
VOLUME ["/data"]
USER nonroot
HEALTHCHECK --interval=30s --timeout=5s --start-period=15s --retries=3 CMD ["/usr/local/bin/sunkenstar", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/sunkenstar"]
CMD ["serve"]
