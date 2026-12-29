#!/bin/bash
# cpu.sh <label> <batch> <columns> <connections> <seconds>: CPU time of the REST server per request.
pid=$(cat /work/run/rdrs/pid); t() { awk '{print $14+$15}' /proc/$pid/stat; }
a=$(t)
HOME=/work/run BATCH=$2 NCOL=$3 wrk -t2 -c"$4" -d"$5" --latency -s "$(dirname "$0")/p.lua" https://localhost:4416 > /tmp/wrk.out 2>&1
b=$(t); req=$(awk '/requests in/{print $1}' /tmp/wrk.out); bad=$(grep -c "^status" /tmp/wrk.out)
awk -v l="$1" -v a="$a" -v b="$b" -v r="$req" -v bad="$bad" -v hz="$(getconf CLK_TCK)" -v s="$5" 'BEGIN{printf "CPU %-28s %8.1f us/request  %9.0f requests/s  bad %d\n", l, (b-a)/hz*1e6/r, r/s, bad}'
grep -E "99%" /tmp/wrk.out | sed 's/^/      p99 /'
