#!/bin/sh
# Exercise the image with a disposable volume and synthetic configuration.
set -eu
image=${1:?expected a local SkyFeed image}
directory=$(mktemp -d)
volume=''
cleanup() {
    if [ -n "$volume" ]; then
        docker volume rm "$volume" >/dev/null
    fi
    if [ -f "$directory/token" ]; then
        unlink "$directory/token"
    fi
    rmdir "$directory"
}
trap cleanup EXIT
volume=$(docker volume create)
printf '%s' 'synthetic.recovery.token' >"$directory/token"
chmod 0444 "$directory/token"

# A new volume inherits the image's writable /tmp directory. Every process
# retains the image's non-root identity and gets no network access.
run_store() {
    docker run --rm --pull=never --read-only --network none --cap-drop=ALL \
        --security-opt=no-new-privileges \
        -v "$volume:/tmp" -v "$directory/token:/run/secrets/token:ro" \
        -e SKYFEED_DISCORD_TOKEN_FILE=/run/secrets/token \
        -e SKYFEED_DISCORD_APPLICATION_ID=1 \
        -e SKYFEED_DISCORD_GUILD_ID=2 \
        -e SKYFEED_ADSB_BASE_URL=http://192.0.2.1/data \
        -e SKYFEED_DATABASE_PATH=/tmp/skyfeed.db \
        "$image" "$@"
}
run_store migrate
run_store backup /tmp/check.db

# No configuration or secrets. The backup and its directory are read-only.
docker run --rm --pull=never --network none --read-only --cap-drop=ALL \
    --security-opt=no-new-privileges -v "$volume:/input:ro" \
    --tmpfs /tmp:rw,noexec,nosuid,nodev,size=64m,mode=1777 \
    "$image" backup verify /input/check.db /tmp
run_store restore /tmp/check.db
run_store migrate
