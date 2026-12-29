#!/bin/bash
# go_suite.sh <rdrs2 binary> <package>...: the server's Go integration tests against a second
# REST server, with Hopsworks API keys and TLS as the MTR suite rdrs2-golang configures it.
set -uo pipefail
bin=$1; shift
W=/work/run/go; mkdir -p $W; D="$GITHUB_WORKSPACE/mysql-test/std_data/hopsworks_fake_certificates"
cat > $W/config.json <<JSON
{
  "PIDFile": "$W/rdrs.pid",
  "Internal": {"FeatureStoreScanTableScanPolicy": "allow", "FeatureStoreScanBatchSize": 256},
  "REST": {"ServerIP": "127.0.0.1", "ServerPort": 5406, "ProbePort": 5407, "UploadPath": "/tmp/rdrs-uploads-go"},
  "RateLimit": {"Enable": false, "Identity": "apikey", "FullAPIKey": false},
  "RonDB": {"Mgmds": [{"IP": "127.0.0.1", "Port": 1186}], "OpRetryInitialDelayInMS": 500, "OpRetryJitterInMS": 100},
  "Security": {
    "InsecureAllowAll": false,
    "TLS": {"EnableTLS": true, "RequireAndVerifyClientCert": false,
            "CertificateFile": "$D/hw_service_and_intermediate.pem", "PrivateKeyFile": "$D/hw_service.key",
            "RootCACertFile": "$D/hw_root.pem"},
    "APIKey": {"UseHopsworksAPIKeys": true, "CacheRefreshIntervalMS": 5000}
  },
  "Log": {"Level": "INFO", "LogQueries": true},
  "Testing": {"MySQL": {"Servers": [{"IP": "127.0.0.1", "Port": 3306}], "User": "root", "Password": ""}}
}
JSON
ulimit -n 65536 2>/dev/null
nohup "$bin" --config $W/config.json > $W/rdrs.log 2>&1 &
pid=$!
for attempt in $(seq 1 90); do
    curl -s -o /dev/null http://127.0.0.1:5407/0.1.0/ping && break
    [ -d /proc/$pid ] || { echo "the REST server for the Go tests did not start"; tail -30 $W/rdrs.log; exit 1; }
    sleep 1
done
export RDRS_CONFIG_FILE=$W/config.json
cd "$GITHUB_WORKSPACE/storage/ndb/rest-server2/server/test_go" || exit 1
bad=0
for p in "$@"; do
    if timeout 1800 go test -count 1 "hopsworks.ai/rdrs2/internal/integrationtests/$p" > "$W/$p.log" 2>&1; then
        echo "PASS go $p: $(tail -1 "$W/$p.log")"
    else
        echo "FAIL go $p"; grep -E "^\s*(--- FAIL|FAIL|panic)" "$W/$p.log" | head -40; tail -25 "$W/$p.log"; bad=1
    fi
    [ -d /proc/$pid ] || { echo "the REST server died during $p"; tail -40 $W/rdrs.log; bad=1; break; }
done
kill $pid 2>/dev/null
grep -nE "AddressSanitizer|runtime error" $W/rdrs.log | head -20
exit $bad
