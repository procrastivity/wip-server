# syntax=docker/dockerfile:1
FROM debian:stable-slim

COPY dist/wip-server /usr/local/bin/wip-server
RUN install -d -o 65532 -g 65532 -m 0700 /var/lib/wip-server

USER 65532:65532
ENTRYPOINT ["/usr/local/bin/wip-server"]
CMD ["serve", "--state-dir", "/var/lib/wip-server"]
