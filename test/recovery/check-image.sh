#!/bin/sh
# Exercise the image with a disposable volume and synthetic configuration.
set -eu
image=${1:?expected a local SkyFeed image}
directory=$(mktemp -d)
volume=''
agent_volume=''
cleanup() {
    if [ -n "$volume" ]; then
        docker volume rm "$volume" >/dev/null
    fi
    if [ -n "$agent_volume" ]; then
        docker volume rm "$agent_volume" >/dev/null
    fi
    if [ -f "$directory/secrets/discord_token" ]; then
        unlink "$directory/secrets/discord_token"
    fi
    rmdir "$directory/secrets" "$directory"
}
trap cleanup EXIT
mkdir -m 0700 "$directory/secrets"
volume=$(docker volume create)
agent_volume=$(docker volume create)
printf '%s' 'synthetic.recovery.token' >"$directory/secrets/discord_token"
if command -v setfacl >/dev/null && [ "$(uname -s)" = Linux ]; then
    helper=$(cd "$(dirname "$0")/../.." && pwd)/deploy/compose-access.sh
    (cd "$directory" && sh "$helper" discord "$image")
else
    # Only synthetic test data under a private temporary parent.
    chmod 0444 "$directory/secrets/discord_token"
fi

# Test the exact volume paths used by Compose. Keep the image's non-root
# identity, a read-only root filesystem and no network access.
data=/var/lib/skyfeed
run_store() {
    docker run --rm --pull=never --read-only --network none --cap-drop=ALL \
        --security-opt=no-new-privileges \
        -v "$volume:/var/lib/skyfeed" -v "$agent_volume:/var/lib/skyfeed-agent" \
        -v "$directory/secrets/discord_token:/run/secrets/token:ro" \
        -e SKYFEED_DISCORD_TOKEN_FILE=/run/secrets/token \
        -e SKYFEED_DISCORD_APPLICATION_ID=1 \
        -e SKYFEED_DISCORD_GUILD_ID=2 \
        -e SKYFEED_ADSB_BASE_URL=http://192.0.2.1/data \
        -e SKYFEED_DATABASE_PATH="$data/skyfeed.db" \
        "$image" "$@"
}
# Both binaries use the same UID. Probe a file in each empty volume.
data=/var/lib/skyfeed-agent run_store migrate
run_store migrate
run_store backup /var/lib/skyfeed/check.db

# No configuration or secrets. The backup and its directory are read-only.
docker run --rm --pull=never --network none --read-only --cap-drop=ALL \
    --security-opt=no-new-privileges -v "$volume:/input:ro" \
    --tmpfs /tmp:rw,noexec,nosuid,nodev,size=64m,mode=1777 \
    "$image" backup verify /input/check.db /tmp
run_store restore /var/lib/skyfeed/check.db
run_store migrate
