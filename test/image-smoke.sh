#!/usr/bin/env bash
# Smoke-test a console-xconnect image the way containerlab runs it: no
# network, the lab's consoles directory bound at /consoles, short-form cables.
# Needs docker and socat.
set -euo pipefail

image=${1:?usage: $0 IMAGE}
dir=$(mktemp -d)
name=xc-smoke-$$
cleanup() {
	docker rm -f "$name" >/dev/null 2>&1 || true
	jobs -p | xargs -r kill 2>/dev/null || true
	rm -rf "$dir"
}
trap cleanup EXIT

fail() {
	echo "FAIL: $*" >&2
	docker logs "$name" 2>&1 | sed 's/^/  xc: /' >&2 || true
	exit 1
}

# An invalid cable list is rejected with exit status 2.
status=0
docker run --rm --network none -e XC_CABLES='og1/port01' "$image" 2>/dev/null || status=$?
[[ $status == 2 ]] || fail "invalid XC_CABLES: exit status $status, want 2"

# Stand-ins: a device console that sends a line, and a console server port
# that records what it receives.
mkdir -p "$dir/consoles/og1" "$dir/consoles/dev1"
(echo "hello from dev1"; sleep 30) | socat -u - UNIX-LISTEN:"$dir/consoles/dev1/console.sock" &
socat -u UNIX-LISTEN:"$dir/consoles/og1/port01.sock" - >"$dir/received" &

docker run -d --name "$name" --network none \
	-v "$dir/consoles:/consoles" \
	-e XC_CABLES='og1/port01 dev1/console' \
	"$image" >/dev/null

for _ in $(seq 50); do
	grep -q "hello from dev1" "$dir/received" && break
	sleep 0.2
done
grep -q "hello from dev1" "$dir/received" || fail "data did not cross the cable"

# It stops cleanly on SIGTERM.
docker stop -t 5 "$name" >/dev/null
status=$(docker inspect -f '{{.State.ExitCode}}' "$name")
[[ $status == 0 ]] || fail "exit status $status after docker stop, want 0"

echo "ok"
