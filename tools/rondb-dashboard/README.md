# RonDB Dashboard

A web UI that shows the state of a RonDB cluster. One binary, no database of its own, no request to any other site. It reads, except that accounts in `adminUsers` can change quotas and limits and start a backup.

| Page | Shows |
|---|---|
| Overview | Health, what needs attention, operations and requests per second, data memory |
| Topology | Every server, node groups and replicas, arbitrator, links of the data nodes |
| Data nodes | CPU per thread, memory by use, REDO and UNDO logs, checkpoints |
| MySQL servers | Connections, statements per second, statements by total time |
| REST servers | Requests, errors and latency per endpoint, buffers, slow scans |
| Tables | Memory, disk and load per table, tables with one busy fragment |
| Fragment heatmap | Load per fragment and node over time |
| Transactions | Open transactions, lock waits |
| Events | The cluster log of the management servers |
| Quotas and limits | What a database or a user may use, and how much a database does use |
| Backups | The backups in object storage, the latest runs, and a new one on demand. With Kubernetes only |

Supported is RonDB 26.10.

## Try it

```bash
make demo
```

This shows a simulated cluster at http://127.0.0.1:8480 (user `demo`, password `demo`). Other scenarios: `rondb-dashboard --demo healthy|degraded|down|nosql`.

## Build

`make` needs Go 1.27, Node.js 24 and pnpm 10. It builds the UI into `ui/dist` and then the binary, which contains it. `make test` runs all tests, `make image` builds a container image.

In a RonDB build the dashboard is off by default: `cmake -DWITH_RONDB_DASHBOARD=ON`.

UI development: `rondb-dashboard --demo degraded`, and `pnpm --dir ui dev` next to it.

## Configure

`rondb-dashboard -config /etc/rondb-dashboard/config.json`. Unknown keys are an error.

```json
{
  "clusterName": "production",
  "listen": ":8480",
  "certFile": "/etc/rondb-dashboard/tls.crt",
  "keyFile": "/etc/rondb-dashboard/tls.key",
  "allowedUsers": ["ops", "dev"],
  "adminUsers": ["ops"],
  "dataNodes": { "nodeGroups": 1, "activeReplicas": 2 },
  "management": { "addresses": ["mgm-1:1186", "mgm-2:1186"], "expected": 2 },
  "mysql": {
    "addresses": ["mysql-1:3306", "mysql-2:3306"],
    "expected": 2,
    "user": "rondbdashboard",
    "passwordFile": "/etc/rondb-dashboard/mysql-password"
  },
  "rest": { "addresses": ["rdrs-1:4406", "rdrs-2:4406"], "expected": 2 }
}
```

| Key | Meaning |
|---|---|
| `listen` | Default `127.0.0.1:8480` |
| `certFile`, `keyFile` | Certificate of the dashboard, read again when the file changes |
| `allowPlainHttp` | Serve without a certificate, on a loopback address only |
| `behindProxy` | Take the address of the client from the last entry of `X-Forwarded-For`, for the log and the limit of failed logins. Only behind a proxy that sets the header and cannot be bypassed |
| `allowedUsers` | MySQL accounts that may log in. Empty admits nobody |
| `adminUsers` | Those of `allowedUsers` that may change something. Empty makes the dashboard read-only |
| `backups` | Written by the Helm chart: `socket` of the backup agent, `namespace`, `cronJob`, `remote` (as rclone names it), `location` and `retention` |
| `dataNodes` | Node groups and active replicas there should be |
| `management`, `mysql`, `rest` | `addresses` as host:port, and how many servers are `expected`. A host with several addresses stands for one server each. `management` and `rest` can be left out |
| `lakeSync` | `addresses` and `expected` as above, `lateAfterSeconds` (default 300) and `tables`, see [Iceberg sync](#iceberg-sync) |
| `<tier>.tls` | `enabled`, `caFile` (default: the CAs of the system), `serverName`, `clientCertFile`, `clientKeyFile`. The certificate of the server is always verified. Not available for `management`: a management server that requires TLS is reported as such |

`-health-check` asks the running dashboard whether it is alive, for a container probe.

With Kubernetes, the RonDB Helm chart does all of this: `dashboard.enabled=true`.

## Accounts

The dashboard reads the cluster with an account of its own:

```sql
CREATE USER 'rondbdashboard'@'%' IDENTIFIED BY '...';
GRANT NDB_STORED_USER ON *.* TO 'rondbdashboard'@'%';
GRANT SELECT ON ndbinfo.* TO 'rondbdashboard'@'%';
GRANT SELECT ON performance_schema.events_statements_summary_by_digest TO 'rondbdashboard'@'%';
```

`NDB_STORED_USER` makes the account exist on every MySQL server.

People log in with a MySQL account in `allowedUsers`; the dashboard checks the password with a MySQL server. The privileges of that account do not matter: everyone on the list sees the statements (with values replaced), tables and transactions of every database. A session ends after 30 minutes without use and after 8 hours. When no MySQL server can be reached nobody new can log in; sessions that exist go on.

## Quotas and limits

The CPU time is an estimate that RonDB makes from the work: about 0.5 µs for a lookup of a small row (`*_RATE` in `Dblqh.hpp`). In a test with RonDB 26.10.3 that limit had no effect for a MySQL user, only for a database; rows per transaction worked for both.

The dashboard uses the management protocol, like `DATABASE QUOTA` and `USER` in `ndb_mgm`. A change is refused when somebody else has changed the same entry since the page showed it, and is one line in the log, with the account and the values.

Limits are for each data node: the page compares them with the node that has most of a database.

| Limit | For | Enforced |
|---|---|---|
| Memory, disk | database | Writes fail (error 239) from 115% of the quota on, until the use is down to 105%. Whole pages count |
| Rows per transaction | database, user | Error 247 |
| Parallel transactions | database | Error 248 |
| CPU time per second | database, user | With `ActivateRateLimits=1` in the configuration of the data nodes |

Limits of a user need clients that send the user: MySQL servers with `ndb-user-rate-limits`, REST servers with `RateLimit.Enable`, where the user is the part of the API key before the dot. With `RateLimit.FullAPIKey` it is the whole key: such an entry is shown without the secret, and cannot be changed here. RonDB also stores a limit on parallel complex queries, which has no effect; the dashboard keeps its value and does not offer it.

## Backups

`rondb-dashboard -backup-agent` is a second process, in a container with `kubectl` and `rclone`. It lists the backups and creates a Job from the CronJob of the Helm chart. The web server asks it over a unix socket, and has neither the Kubernetes token nor the credentials of the object storage. `-install <path>` copies the program into that container. The dashboard cannot restore or delete backups.

## Iceberg sync

lakeSync copies the changes of tables to Apache Iceberg. The dashboard reads `/metrics` and `/readyz` of its servers, which need no account:

```json
"lakeSync": {
  "addresses": ["cluster-lakesync:8080"],
  "expected": 2,
  "lateAfterSeconds": 300,
  "tables": [
    { "database": "shop", "table": "orders", "mode": "append", "target": "lake.shop.orders" },
    { "database": "shop", "table": "stock", "mode": "mirror", "target": "lake.shop.stock" }
  ]
}
```

`tables` tells what lakeSync does not: `mode`, `target`, and `deletes` when the configuration of lakeSync sets it. `target` is only shown. The Helm chart writes all of this. For a cluster of the RonDB operator the address is `<cluster>-lakesync:8080`.

| State | Meaning |
|---|---|
| Up to date | Nothing was written since the last change that was copied |
| Following | The table is being written |
| Not known | lakeSync does not answer, or the dashboard has not seen all writes since the last copied change. After the start of the dashboard this lasts for up to an hour for a table without writes |
| Late | Writes wait for longer than `lateAfterSeconds` |
| Fails | Commits failed in the last 3 minutes, and none succeeded since |
| First load | Nothing is committed yet |

lakeSync moves the position of a table without changes once an hour, so its age alone does not tell a table that waits from one that has no writes. The dashboard compares it with the committed changes per table (`tot_commits` in `ndbinfo.operations_per_fragment`), which it reads every minute, and shows for how long the oldest of them waits. Of a write in the same minute as the last copied change it cannot say whether it is copied; the details of the table say so. Deletes do not count when lakeSync ignores them, which is its default for tables with a TTL.

## TTL clean-up

The REST servers remove expired rows, and count them per table since their start. The dashboard adds up what the servers counted in the last 5 minutes, hour and 24 hours. `*` marks a time that it has not covered in full, because it started later. Rows that were removed while a server gave no numbers are spread evenly over that time.

## How it measures

- Every 10 seconds: node states, memory, logs, CPU, links, coordinator counters, REST and lakeSync metrics. Kept for 1 hour in memory.
- Every 30 seconds: quotas, for the Overview, and the counters of the TTL clean-up.
- Rows removed by the TTL clean-up and rows copied to Iceberg are kept for 24 hours.
- Every 60 seconds: operations per fragment. Kept for 6 hours.
- When a page asks: statements, tables, transactions, lock waits, slow scans. Equal requests share one query for 5 seconds.
- A sample that takes longer than 2 seconds doubles its interval, up to 10 minutes.
- Reads and writes per second come from the transaction coordinators, which count an operation once. The load per fragment counts each replica.
- A restart loses the history. Use Prometheus to keep metrics.

## Licences

GPL version 2, like RonDB. `THIRD-PARTY-NOTICES` lists the software that is included.
