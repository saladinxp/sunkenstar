# 发版时用的镜像：直接放进 GoReleaser 编译好的程序，和安装包里的是同一个文件，几种架构不用各编译一遍。
# 自己从源码构建用根目录的 Dockerfile，两边运行时的设置要一样。
#
#   目录里先放好 LICENSE、THIRD_PARTY_NOTICES.txt、空的 data/、amd64/sunkenstar、arm64/sunkenstar
FROM gcr.io/distroless/static-debian12:nonroot
ARG TARGETARCH
LABEL org.opencontainers.image.title="SunkenStar" \
      org.opencontainers.image.source="https://github.com/saladinxp/sunkenstar" \
      org.opencontainers.image.licenses="AGPL-3.0-only"
COPY LICENSE THIRD_PARTY_NOTICES.txt /licenses/
COPY ${TARGETARCH}/sunkenstar /usr/local/bin/sunkenstar
COPY --chown=nonroot:nonroot data /data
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
