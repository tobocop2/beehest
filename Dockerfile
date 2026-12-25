# The release image. goreleaser builds the binary and copies it into the build context under $TARGETPLATFORM.
FROM alpine:3.23

# git and openssh-client are the tools that a workflow runs on the repositories it drives. make runs the default gate, "make check":
# "beehest init" needs it. The image holds no agent program.
# hadolint ignore=DL3018
RUN apk add --no-cache git make openssh-client ca-certificates \
    && adduser -D -u 1000 beehest

ARG TARGETPLATFORM
COPY $TARGETPLATFORM/beehest /usr/local/bin/beehest
COPY LICENSE THIRD_PARTY_NOTICES /usr/share/licenses/beehest/

USER beehest
ENV HOME=/home/beehest
WORKDIR /home/beehest

ENTRYPOINT ["/usr/local/bin/beehest"]
