FROM docker.io/alpine:20250108
ARG TARGETPLATFORM
ENV READFLOW_DOCKER="1" \
	READFLOW_SOURCE="database" \
	READFLOW_TARGETS="anilist,hardcover" \
	READFLOW_SOURCE_DATABASE_CALIBRE="/data/metadata.db" \
	READFLOW_SOURCE_DATABASE_CALIBREWEB="/data/app.db" \
	CRON_SCHEDULE="@hourly"

COPY packaging/entrypoint.sh /
RUN chmod +x /entrypoint.sh && \
	apk add --no-cache supercronic
COPY $TARGETPLATFORM/readflow /bin

ENTRYPOINT ["/entrypoint.sh"]

CMD ["supercronic", "-no-reap", "/tmp/crontab"]
