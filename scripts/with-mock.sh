#!/usr/bin/env bash
# Run a command with the in-repo mock target available on 127.0.0.1:9000.
# If something already listens there (say `make mock` in another
# terminal), it is used as is; otherwise the mock is started for the
# duration of the command and stopped afterwards.
#
#   scripts/with-mock.sh bin/rteval run scenarios/golden --target mock
set -euo pipefail
cd "$(dirname "$0")/.."
listening() { (exec 3<>/dev/tcp/127.0.0.1/9000) 2>/dev/null; }
if listening; then
  exec "$@"
fi
mkdir -p runs
./bin/rteval-testtarget -addr 127.0.0.1:9000 >runs/mock.log 2>&1 &
mock=$!
trap 'kill $mock 2>/dev/null || true' EXIT
for _ in $(seq 50); do listening && break; sleep 0.1; done
listening || { echo "with-mock: the mock did not start (see runs/mock.log)" >&2; exit 2; }
"$@"
