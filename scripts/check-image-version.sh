#!/bin/sh
# Verify a local image without credentials, writable mounts or network access.
set -eu
image=${1:?image reference required}
tag=${2:?version tag required}
sha=${3:?commit required}

revision=$(docker image inspect --format '{{index .Config.Labels "org.opencontainers.image.revision"}}' "$image")
created=$(docker image inspect --format '{{index .Config.Labels "org.opencontainers.image.created"}}' "$image")
if [ "$revision" != "$sha" ]; then
    echo "OCI revision does not match release commit $sha" >&2
    exit 1
fi
case "$created" in
    ????-??-??T??:??:??*Z) ;;
    *) echo "Missing UTC image creation date" >&2; exit 1 ;;
esac
for name in skyfeed skyfeed-agent; do
    actual=$(docker run --rm --network none --read-only --cap-drop ALL \
        --security-opt no-new-privileges --entrypoint "/$name" "$image" version)
    if [ "$actual" != "$name version=$tag commit=$sha build_date=$created" ]; then
        echo "$name version differs from release metadata" >&2
        exit 1
    fi
    printf '%s\n' "$actual"
done
