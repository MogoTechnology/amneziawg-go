# mogo-awg: server image with the Mogo amneziawg-go fork (slot table / on-demand peers).
# Build from the repository root:
#   docker build -f mogo/docker/Dockerfile -t ghcr.io/mogotechnology/mogo-awg:<fork tag> .
# CI: .github/workflows/mogo-awg-image.yml (pushes on fork tags v*-mogo.N).

FROM golang:1.25.12 AS awg
COPY . /awg
WORKDIR /awg
RUN go mod download && \
    go mod verify && \
    go build -ldflags '-linkmode external -extldflags "-fno-PIC -static"' -v -o /usr/bin

FROM alpine:3.19 AS tools
ARG AWGTOOLS_COMMIT="v3.1.20260812"

RUN apk add --no-cache git build-base linux-headers && \
    git clone https://github.com/amnezia-vpn/amneziawg-tools.git /amneziawg-tools && \
    cd /amneziawg-tools && git checkout ${AWGTOOLS_COMMIT} && \
    cd src && make

FROM alpine:3.19

RUN apk --no-cache add iproute2 bash
COPY --from=tools /amneziawg-tools/src/wg /usr/bin/awg
COPY --from=tools /amneziawg-tools/src/wg-quick/linux.bash /usr/bin/awg-quick
COPY --from=awg /usr/bin/amneziawg-go /usr/bin/amneziawg-go
COPY mogo/docker/entrypoint.sh /usr/local/bin/mogo-awg-entrypoint.sh
RUN chmod +x /usr/bin/awg /usr/bin/awg-quick /usr/local/bin/mogo-awg-entrypoint.sh && \
    ln -s /usr/bin/awg /usr/bin/wg && \
    ln -s /usr/bin/awg-quick /usr/bin/wg-quick

# amneziawg-go only keeps stdout/stderr after daemonizing when LOG_LEVEL is set;
# "error" keeps the periodic slot table stats in `docker logs`.
ENV LOG_LEVEL=error

ENTRYPOINT ["/usr/local/bin/mogo-awg-entrypoint.sh"]
