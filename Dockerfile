FROM alpine:3.24
RUN apk --no-cache add ca-certificates tzdata

RUN addgroup np && adduser -D -G np np

COPY dist/zonemanager /usr/local/bin/zonemanager

USER np

ENTRYPOINT ["/usr/local/bin/zonemanager"]
