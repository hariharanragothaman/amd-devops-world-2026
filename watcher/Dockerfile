# The watcher binary is cross-compiled on the host (see `make build`) so this
# build needs no network and no base image.
FROM scratch
COPY bin/watcher /watcher
USER 65532:65532
ENTRYPOINT ["/watcher"]
