#!/bin/bash
# rdrs.sh <rdrs2 binary> [name]: (re)starts the REST server and waits for it.
set -uo pipefail
cd /work/run/rdrs; name="${2:-rdrs}"
if [ -s pid ]; then kill "$(cat pid)" 2>/dev/null; for i in $(seq 30); do [ -d "/proc/$(cat pid)" ] || break; sleep 0.5; done; fi
ulimit -n 65536 2>/dev/null
nohup "$1" --config /work/run/rdrs/rest_api.json > "$name.log" 2>&1 &
echo $! > pid
for attempt in $(seq 1 90); do
    if curl -s --cacert server.crt -o /dev/null https://localhost:4416/0.1.0/ping; then echo "$name answers"; exit 0; fi
    [ -d "/proc/$(cat pid)" ] || break
    sleep 1
done
tail -40 "$name.log"; exit 1
