FROM docker.io/alpine:latest
ARG TARGETPLATFORM
ENV CRON_SCHEDULE="@hourly" \
  READFLOW_CONFIG_DIR="/config"

COPY packaging/entrypoint.sh /
RUN chmod +x /entrypoint.sh && \
	apk add --no-cache supercronic
COPY $TARGETPLATFORM/readflow /bin

VOLUME /config

ENTRYPOINT ["/entrypoint.sh"]

CMD ["supercronic", "-no-reap", "/tmp/crontab"]
