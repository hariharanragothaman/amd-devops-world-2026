# One image for the four demo workers. The binaries are cross-compiled on the
# host (see `make build`) so this build needs no network and no base image.
FROM scratch
COPY bin/widget-operator bin/build-agent bin/job-producer bin/config-syncer /
USER 65532:65532
