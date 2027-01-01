# Docker Copilot integrated image
FROM alpine:3.25.1@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e
LABEL authors="onlyLTY"
WORKDIR /app

ARG TARGETOS
ARG TARGETARCH

COPY release/${TARGETOS}/${TARGETARCH}/dockerCopilot ./dockerCopilot
COPY release/etc/. ./etc
COPY start.sh ./start.sh
RUN apk add --no-cache tzdata \
    && rm -f /var/log/apk.log \
    && chmod +x start.sh \
    && chmod +x dockerCopilot

# 设置环境变量
ENV secretKey="" \
    DOCKER_HOST="unix:///var/run/docker.sock" \
    BACKUP_DIR="/data/backups" \
    WORKDIR="/app" \
    TZ="Asia/Shanghai"

VOLUME ["/data"]
CMD ["./start.sh"]
