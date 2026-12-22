#!/bin/sh
# Prepare a new Linux Compose bind mount. Never pass a real credential to
# the UID probe. Run from the repository root as the owner of the secret.
set -eu
umask 077
fail() {
    printf '%s\n' "$1" >&2
    exit 1
}
case "${1:-}" in
    discord) secret=secrets/discord_token ;;
    agent) secret=secrets/skyfeed-agent/enrollment_code ;;
    *) fail 'Usage: sh deploy/compose-access.sh discord|agent [LOCAL_IMAGE]' ;;
esac
image=${2:-skyfeed:local}
command -v setfacl >/dev/null || fail 'Install the Linux acl package to use this helper.'
owner=$(id -u)
test ! -L secrets && test -d secrets && test "$(stat -c %u:%a secrets)" = "$owner:700" ||
    fail 'Use a private secrets directory owned by this user with mode 0700.'
if [ "$1" = agent ]; then
    test ! -L secrets/skyfeed-agent && test -d secrets/skyfeed-agent &&
        test "$(stat -c %u secrets/skyfeed-agent)" = "$owner" ||
        fail 'Use a dedicated agent secrets directory owned by this user.'
fi
test ! -L "$secret" && test -f "$secret" && test "$(stat -c %u:%h "$secret")" = "$owner:1" ||
    fail 'Use a regular credential file owned by this user with no other links.'

# Rootless Docker remaps container IDs. Measure the actual host UID with
# a throwaway database under a private parent instead of assuming an offset.
probe=$(mktemp -d)
cleanup() {
    for file in "$probe"/data/probe.db* "$probe/token"; do
        if [ -f "$file" ]; then unlink "$file"; fi
    done
    rmdir "$probe/data" "$probe"
}
trap cleanup EXIT
mkdir "$probe/data"
chmod 0733 "$probe/data"
printf '%s' 'synthetic.probe.token' >"$probe/token"
chmod 0444 "$probe/token"
docker run --rm --pull=never --network none --read-only --cap-drop=ALL \
    --security-opt=no-new-privileges --user 65532:65532 \
    -v "$probe/data:/probe" -v "$probe/token:/run/secrets/token:ro" \
    -e SKYFEED_DISCORD_TOKEN_FILE=/run/secrets/token \
    -e SKYFEED_DISCORD_APPLICATION_ID=1 -e SKYFEED_DISCORD_GUILD_ID=2 \
    -e SKYFEED_ADSB_BASE_URL=http://192.0.2.1/data \
    -e SKYFEED_DATABASE_PATH=/probe/probe.db "$image" migrate >/dev/null
test -f "$probe/data/probe.db" && test ! -L "$probe/data/probe.db" ||
    fail 'Could not identify the mapped user for this Docker daemon.'
mapped=$(stat -c %u "$probe/data/probe.db")
test "$mapped" -gt 0 || fail 'The mapped Docker user must be non-root.'

# Replace existing access ACLs on the selected new credential. The agent
# mounts a directory, so it needs search permission there but no listing.
file_acl='u::rw-,g::---,o::---'
dir_acl='u::rwx,g::---,o::---'
if [ "$mapped" != "$owner" ]; then
    file_acl="$file_acl,u:$mapped:r--"
    dir_acl="$dir_acl,u:$mapped:--x"
fi
setfacl --set="$file_acl" "$secret"
if [ "$1" = agent ]; then
    setfacl --set="$dir_acl" secrets/skyfeed-agent
fi
printf 'Prepared the %s credential for mapped UID %s.\n' "$1" "$mapped"
