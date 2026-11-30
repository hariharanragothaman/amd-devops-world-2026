# The demo's Git server: git-daemon serving one repository, fetch only.
#
# Unlike the other two images this one needs a network to build (the base
# image and two packages). Build it once on a good network; after that the
# layers are cached.
FROM alpine:3.22
RUN apk add --no-cache git git-daemon

ENV REPO=/srv/git/shop-config.git \
    HOME=/tmp \
    GIT_AUTHOR_NAME=release-bot \
    GIT_AUTHOR_EMAIL=release-bot@shop.example.com \
    GIT_COMMITTER_NAME=release-bot \
    GIT_COMMITTER_EMAIL=release-bot@shop.example.com \
    GIT_CONFIG_COUNT=2 \
    GIT_CONFIG_KEY_0=init.defaultBranch \
    GIT_CONFIG_VALUE_0=main \
    GIT_CONFIG_KEY_1=safe.directory \
    GIT_CONFIG_VALUE_1=*

COPY entrypoint.sh set-flag restore-seed /usr/local/bin/
COPY seed /seed

USER 65532:65532
EXPOSE 9418
ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
