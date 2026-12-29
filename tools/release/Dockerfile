# 发版时用的镜像：直接放进 GoReleaser 编译好的程序，和安装包里的是同一个文件，几种架构不用各编译一遍。
# 自己从源码构建用根目录的 Dockerfile，两边运行时的设置要一样。
#
#   目录里先放好 LICENSE、THIRD_PARTY_NOTICES.txt、空的 data/、amd64/sunkenstar、arm64/sunkenstar
FROM gcr.io/distroless/static-debian12:nonroot
ARG TARGETARCH
LABEL org.opencontainers.image.title="SunkenStar" \
      org.opencontainers.image.source="https://github.com/saladinxp/sunkenstar" \
      org.opencontainers.image.licenses="GPL-3.0-only"
COPY LICENSE THIRD_PARTY_NOTICES.txt /licenses/
COPY ${TARGETARCH}/sunkenstar /usr/local/bin/sunkenstar
COPY --chown=nonroot:nonroot data /data
# 镜像里的程序是 root 的，换不掉。在后台升级时，新版本放在数据卷里，启动时由镜像里这份验过签名再换过去，见 docs/design.md 5.4
ENV SUNKENSTAR_ADDR=:8080 \
    SUNKENSTAR_DATA_DIR=/data \
    SUNKENSTAR_IN_IMAGE=1
EXPOSE 8080
VOLUME ["/data"]
USER nonroot
HEALTHCHECK --interval=30s --timeout=5s --start-period=15s --retries=3 CMD ["/usr/local/bin/sunkenstar", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/sunkenstar"]
CMD ["serve"]
