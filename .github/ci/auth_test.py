"""Checks of the REST server's MySQL authentication mode against a running
server started by setup.sh. Run in the build pod:

  /work/venv/bin/python test/rdrs/auth_test.py

Every check names the user, the request and the status it must get. The
users and their grants are created by setup.sh.
"""
import json
import pathlib
import sys
import time

import pymysql
import requests
import urllib3

urllib3.disable_warnings()

BASE = "https://localhost:4416"
PASSWORD = pathlib.Path("/work/run/rdrs/password").read_text()
failures = []
checks = 0


def call(method, path, user=None, password=None, body=None, headers=None):
    auth = None
    if user is not None:
        auth = (user, PASSWORD if password is None else password)
    return requests.request(
        method,
        BASE + path,
        auth=auth,
        data=None if body is None else json.dumps(body),
        headers=headers,
        verify=False,
        timeout=20,
    )


def expect(what, response, statuses):
    global checks
    checks += 1
    statuses = statuses if isinstance(statuses, (list, tuple)) else [statuses]
    if response.status_code not in statuses:
        failures.append(f"{what}: got {response.status_code}, want {statuses}: {response.text[:200]}")


def pk_read(user, table="t", columns=None, db="authdb", key=1, **kwargs):
    body = {"filters": [{"column": "id", "value": key}]}
    if columns is not None:
        body["readColumns"] = [{"column": c} for c in columns]
    return call("POST", f"/0.1.0/{db}/{table}/pk-read", user, body=body, **kwargs)


def batch_read(user, columns):
    body = {"filters": [{"column": "id", "value": 1}]}
    if columns is not None:
        body["readColumns"] = [{"column": c} for c in columns]
    operation = {"method": "POST", "relative-url": "authdb/t/pk-read", "body": body}
    return call("POST", "/0.1.0/batch", user, body={"operations": [operation]})


def batch_of(user, *operations, shared=None):
    """A batch of (table, read columns, filter column) reads; None: every column, or those of
    `shared`, the columns named once for the batch."""
    items = []
    for table, columns, key in operations:
        body = {"filters": [{"column": key, "value": 1}]}
        if columns is not None:
            body["readColumns"] = [{"column": c} for c in columns]
        items.append({"method": "POST", "relative-url": f"authdb/{table}/pk-read", "body": body})
    body = {"operations": items}
    if shared is not None:
        body["readColumns"] = [{"column": c} for c in shared]
    return call("POST", "/0.1.0/batch", user, body=body)


def write(user, kind, key, values):
    body = {
        "filters": [{"column": "id", "value": key}],
        "writeColumns": [{"column": c, "value": v} for c, v in values.items()],
    }
    operation = {"method": "POST", "relative-url": f"authdb/t/pk-{kind}", "body": body}
    return call("POST", "/0.1.0/batchwrite", user, body={"operations": [operation]})


def delete(user, key, read=None):
    body = {"filters": [{"column": "id", "value": key}]}
    if read:
        body["readColumns"] = [{"column": c} for c in read]
    operation = {"method": "POST", "relative-url": "authdb/t/pk-delete", "body": body}
    return call("DELETE", "/0.1.0/batchdelete", user, body={"operations": [operation]})


def scan(user, columns=None, filter_column=None):
    body = {"limit": 10}
    if columns is not None:
        body["readColumns"] = [{"column": c} for c in columns]
    if filter_column is not None:
        body["filters"] = {"op": "CMP", "column": filter_column, "cond": "GE", "value": 0}
    return call("POST", "/0.1.0/authdb/t/scan", user, body=body)


def ronsql(user, query):
    return call("POST", "/0.1.0/ronsql", user, body={"query": query + ";", "database": "authdb"})


def sql(statement):
    connection = pymysql.connect(host="mysqld", user="auth_dba", password=PASSWORD, autocommit=True)
    with connection.cursor() as cursor:
        cursor.execute(statement)
    connection.close()


def logins_of(user):
    """Connections the MySQL server has counted for the user."""
    connection = pymysql.connect(host="mysqld", user="auth_dba", password=PASSWORD, autocommit=True)
    with connection.cursor() as cursor:
        cursor.execute(
            "SELECT COALESCE(SUM(TOTAL_CONNECTIONS), 0) FROM performance_schema.accounts WHERE USER = %s",
            (user,))
        count = int(cursor.fetchone()[0])
    connection.close()
    return count


def main():
    # Logins.
    r = pk_read(None)
    expect("no credentials", r, 401)
    if "basic" not in r.headers.get("WWW-Authenticate", "").lower():
        failures.append("no credentials: the 401 carries no WWW-Authenticate: Basic")
    expect("an API key instead of credentials",
           call("POST", "/0.1.0/authdb/t/pk-read", body={"filters": [{"column": "id", "value": 1}]},
                headers={"X-API-KEY": "abc.def"}), 401)
    expect("a header that is not Basic",
           call("POST", "/0.1.0/authdb/t/pk-read", body={"filters": [{"column": "id", "value": 1}]},
                headers={"Authorization": "Bearer abc"}), 401)
    expect("Basic without a colon",
           call("POST", "/0.1.0/authdb/t/pk-read", body={"filters": [{"column": "id", "value": 1}]},
                headers={"Authorization": "Basic YXV0aF90YWJsZQ=="}), 401)
    expect("wrong password", pk_read("auth_table", password="not-the-password"), 401)
    expect("empty password", pk_read("auth_table", password=""), 401)
    expect("unknown user", pk_read("auth_nobody"), 401)
    expect("locked account", pk_read("auth_locked"), 401)
    expect("expired password", pk_read("auth_expired"), 401)
    expect("a role is not a login", pk_read("auth_reader"), 401)

    # Reads.
    expect("table grant reads the whole row", pk_read("auth_table"), 200)
    expect("table grant reads a column", pk_read("auth_table", columns=["secret"]), 200)
    expect("column grant reads its column", pk_read("auth_column", columns=["a"]), 200)
    expect("column grant, other column", pk_read("auth_column", columns=["secret"]), 401)
    expect("column grant, one column too many", pk_read("auth_column", columns=["a", "secret"]), 401)
    expect("column grant, whole row", pk_read("auth_column"), 401)
    expect("role grant reads", pk_read("auth_role"), 200)
    expect("no grant on the table", pk_read("auth_table", table="other"), 401)
    missing = pk_read("auth_table", table="no_such_table")
    expect("a table that does not exist", missing, 401)
    other = pk_read("auth_table", table="other")
    if missing.text != other.text:
        failures.append("a missing table and a forbidden one answer differently")
    expect("the mysql database, for a user with every right on it",
           call("POST", "/0.1.0/mysql/ndb_sql_metadata/pk-read", "auth_table",
                body={"filters": [{"column": "type", "value": "user"}]}), [400, 401])
    expect("no grant at all", pk_read("auth_admin"), 401)

    expect("batch: table grant", batch_read("auth_table", None), 200)
    expect("batch: column grant, its column", batch_read("auth_column", ["a"]), 200)
    expect("batch: column grant, other column", batch_read("auth_column", ["b"]), 401)
    expect("batch: no credentials", batch_read(None, ["a"]), 401)
    # The server skips a list of names equal to the one before it.
    mine = ("t", ["a"], "id")
    expect("batch: the same columns three times", batch_of("auth_column", mine, mine, mine), 200)
    for what, forbidden in (
        ("another column", ("t", ["b"], "id")),
        ("one column more", ("t", ["a", "b"], "id")),
        ("another filter column", ("t", ["a"], "b")),
        ("the whole row", ("t", None, "id")),
        ("the same columns of another table", ("other", ["a"], "id")),
    ):
        for position in range(4):
            operations = [mine, mine, mine]
            operations.insert(position, forbidden)
            expect(f"batch: {what}, as operation {position}",
                   batch_of("auth_column", *operations), 401)
    unnamed = ("t", None, "id")
    expect("batch: columns named once",
           batch_of("auth_column", unnamed, unnamed, shared=["a"]), 200)
    expect("batch: columns named once, and by a read itself",
           batch_of("auth_column", unnamed, mine, shared=["a"]), 200)
    expect("batch: columns named once, one not granted",
           batch_of("auth_column", unnamed, unnamed, shared=["a", "b"]), 401)
    expect("batch: columns named once, a read names another",
           batch_of("auth_column", unnamed, ("t", ["b"], "id"), shared=["a"]), 401)
    expect("batch: columns named once, another table",
           batch_of("auth_column", unnamed, ("other", None, "id"), shared=["a"]), 401)
    expect("batch: columns named once, an empty list",
           batch_of("auth_column", unnamed, unnamed, shared=[]), 401)
    expect("batch: columns named once, an invalid name",
           batch_of("auth_table", unnamed, unnamed, shared=["x" * 65]), 400)
    expect("batch: an invalid name after equal lists",
           batch_of("auth_table", mine, mine, ("t", ["x" * 65], "id")), 400)

    expect("scan: table grant", scan("auth_table"), 200)
    expect("scan: column grant, its column", scan("auth_column", ["a"]), 200)
    expect("scan: column grant, filter on another column",
           scan("auth_column", ["a"], filter_column="secret"), 401)
    expect("scan: column grant, whole rows", scan("auth_column"), 401)
    expect("scan: no credentials", scan(None, ["a"]), 401)

    # Writes.
    expect("insert: column grant, its columns", write("auth_column", "insert", 100, {"a": 1}), 200)
    expect("insert: column grant, other column", write("auth_column", "insert", 101, {"b": 1}), 401)
    expect("update: column grant, its column", write("auth_column", "update", 100, {"a": 2}), 200)
    expect("update: column grant, other column", write("auth_column", "update", 100, {"b": 2}), 401)
    expect("write: column grant, its column", write("auth_column", "write", 100, {"a": 3}), 200)
    expect("write: column grant, other column", write("auth_column", "write", 100, {"secret": 3}), 401)
    expect("insert: read-only role", write("auth_role", "insert", 102, {"a": 1}), 401)
    expect("update: read-only role", write("auth_role", "update", 1, {"a": 1}), 401)
    expect("insert: table grant", write("auth_table", "insert", 103, {"a": 1, "b": 2, "secret": 3}), 200)
    expect("insert: no credentials", write(None, "insert", 104, {"a": 1}), 401)
    expect("delete: column grant has no DELETE", delete("auth_column", 100), 401)
    expect("delete: read-only role", delete("auth_role", 100), 401)
    expect("delete: no credentials", delete(None, 100), 401)
    expect("delete: table grant", delete("auth_table", 100), 200)
    expect("delete: table grant, returning columns", delete("auth_table", 103, read=["a"]), 200)
    still = pk_read("auth_table", key=1)
    expect("the refused writes changed nothing", still, 200)
    if '"a":10' not in still.text.replace(" ", ""):
        failures.append(f"row 1 changed although every write of it was refused: {still.text[:200]}")
    expect("the refused insert left no row", pk_read("auth_table", key=102), 404)

    # Appends to a ring buffer table.
    def append(user, table, key, values, relative=None):
        body = {
            "filters": [{"column": c, "value": v} for c, v in key.items()],
            "writeColumns": [{"column": c, "value": v} for c, v in values.items()],
        }
        operation = {"method": "POST", "relative-url": f"authdb/{table}/ring-append", "body": body}
        r = call("POST", "/0.1.0/batchwrite", user, body={"operations": [operation]})
        if r.status_code == 200:
            # The request is accepted as a whole; the operation has its own status.
            r.status_code = r.json()["result"][0]["code"]
        return r

    for i in range(5):
        expect(f"ring-append {i}", append("auth_table", "ring", {"user_id": 9}, {"payload": f"p{i}", "n": i}), 200)
    scanned = call("POST", "/0.1.0/authdb/ring/scan", "auth_table",
                   body={"limit": 100, "readColumns": [{"column": "n"}],
                         "filters": {"op": "CMP", "column": "user_id", "cond": "EQ", "value": 9}})
    expect("scan of the ring", scanned, 200)
    kept = sorted(row["n"] for row in scanned.json()["data"] if row["n"] is not None)
    if kept != [2, 3, 4]:
        failures.append(f"a ring of three slots after five appends holds {kept}, want [2, 3, 4]")
    expect("ring-append: the slot column given", append("auth_table", "ring", {"user_id": 9, "ring_idx": 1}, {"n": 1}), 400)
    expect("ring-append: the bookkeeping column given", append("auth_table", "ring", {"user_id": 9}, {"ring_meta": "AA=="}), 400)
    expect("ring-append: not a ring buffer table", append("auth_table", "t", {"id": 700}, {"a": 1}), 400)
    expect("ring-append: read-only role", append("auth_role", "ring", {"user_id": 9}, {"n": 1}), 401)
    expect("ring-append: no credentials", append(None, "ring", {"user_id": 9}, {"n": 1}), 401)
    expect("ring-append with a TTL: a column missing", append("auth_table", "ring_ttl", {"user_id": 9}, {"payload": "x"}), 400)
    expect("ring-append with a TTL: every column", append("auth_table", "ring_ttl", {"user_id": 9}, {"payload": "x", "ts": "2026-12-23 20:00:00.000000"}), 200)

    # RonSQL.
    expect("ronsql: table grant", ronsql("auth_table", "select sum(secret) from t"), 200)
    expect("ronsql: column grant, its column", ronsql("auth_column", "select sum(a) from t"), 200)
    expect("ronsql: column grant, other column", ronsql("auth_column", "select sum(secret) from t"), 401)
    expect("ronsql: column grant, filter on another column",
           ronsql("auth_column", "select sum(a) from t where secret > 0"), 401)
    expect("ronsql: no grant on the table", ronsql("auth_table", "select sum(x) from other"), 401)
    expect("ronsql: no credentials", ronsql(None, "select sum(a) from t"), 401)
    expect("ronsql: an output alias is not a column to have rights on",
           ronsql("auth_column", "select a, count(*) as n from t group by a order by n"), 200)
    expect("ronsql: the same with a column the user may not read",
           ronsql("auth_column", "select secret, count(*) as n from t group by secret order by n"), 401)
    expect("ronsql: count(*) alone, table grant", ronsql("auth_table", "select count(*) from t"), 200)
    expect("ronsql: count(*) alone needs the whole table", ronsql("auth_column", "select count(*) from t"), 401)

    # Routes without table privileges.
    expect("feature store", call("POST", "/0.1.0/feature_store", "auth_table", body={}), 401)
    expect("batch feature store", call("POST", "/0.1.0/batch_feature_store", "auth_table", body={}), 401)
    expect("feature store scan", call("POST", "/0.1.0/feature_store_scan", "auth_table", body={}), 401)
    for path in ("/0.1.0/ttl-purge", "/0.1.0/ttl-purge/config", "/0.1.0/ttl-purge/status",
                 "/0.1.0/ttl-purge/metrics", "/0.1.0/ttl-purge/tables",
                 "/0.1.0/ttl-purge/tables/authdb/t", "/0.1.0/slow-scans"):
        expect(f"GET {path} without credentials", call("GET", path), 401)
        expect(f"GET {path} as an ordinary user", call("GET", path, "auth_table"), 401)
        expect(f"GET {path} as an admin user", call("GET", path, "auth_admin"), [200, 404, 503])
    expect("PUT ttl-purge/config as an ordinary user",
           call("PUT", "/0.1.0/ttl-purge/config", "auth_table", body={}), 401)
    expect("DELETE slow-scans as an ordinary user", call("DELETE", "/0.1.0/slow-scans", "auth_table"), 401)
    expect("ping needs no credentials", call("GET", "/0.1.0/ping"), 200)
    expect("health needs no credentials", call("GET", "/0.1.0/health"), [200, 503])
    expect("metrics as before", call("GET", "/metrics"), 200)
    expect("a path that is no route", call("GET", "/0.1.0/nothing", "auth_table"), 404)

    # What the MySQL server changes is in force within CacheHardTTLMS (4 s here).
    expect("before the revoke", pk_read("auth_change", columns=["a"]), 200)
    sql("REVOKE SELECT (a) ON authdb.t FROM 'auth_change'@'%'")
    time.sleep(4.5)
    expect("after the revoke", pk_read("auth_change", columns=["a"]), 401)
    expect("what was not revoked", scan("auth_change", ["id"]), 200)
    sql("GRANT SELECT (a) ON authdb.t TO 'auth_change'@'%'")
    time.sleep(4.5)
    expect("after the grant", pk_read("auth_change", columns=["a"]), 200)
    sql("ALTER USER 'auth_change'@'%' ACCOUNT LOCK")
    time.sleep(4.5)
    expect("after the account was locked", pk_read("auth_change", columns=["a"]), 401)
    sql("ALTER USER 'auth_change'@'%' ACCOUNT UNLOCK")
    expect("after the account was unlocked", pk_read("auth_change", columns=["a"]), 200)
    sql("ALTER USER 'auth_change'@'%' IDENTIFIED BY 'another-password-1'")
    time.sleep(4.5)
    expect("the old password after a change", pk_read("auth_change", columns=["a"]), 401)
    expect("the new password", pk_read("auth_change", columns=["a"], password="another-password-1"), 200)

    # Repeated failed logins are refused without asking the MySQL server
    # (MaxFailedLogins is 5 here), and a user with a cached login is not
    # locked out by them.
    expect("a good login before the failures", pk_read("auth_role"), 200)
    statuses = [pk_read("auth_role", password=f"wrong-{i}").status_code for i in range(8)]
    global checks
    checks += 1
    if statuses[:5] != [401] * 5 or 429 not in statuses[5:]:
        failures.append(f"failed logins: got {statuses}, want five 401 and then 429")
    expect("the good login during the lockout", pk_read("auth_role"), 200)
    time.sleep(6.5)
    expect("a wrong password after the window", pk_read("auth_role", password="wrong-again"), 401)

    # Many first requests of one user at the same time: all are answered, and the server
    # asks the MySQL server once and not once per request.
    import concurrent.futures
    sql("ALTER USER 'auth_change'@'%' IDENTIFIED BY 'another-password-2'")
    time.sleep(4.5)
    before = logins_of("auth_change")
    with concurrent.futures.ThreadPoolExecutor(32) as pool:
        together = list(pool.map(
            lambda _: pk_read("auth_change", columns=["a"], password="another-password-2").status_code,
            range(64)))
    checks += 1
    if together != [200] * 64:
        failures.append(f"64 first requests at once: got {sorted(set(together))}, want only 200")
    asked = logins_of("auth_change") - before
    checks += 1
    if not 1 <= asked <= 4:
        failures.append(f"64 first requests at once: the MySQL server saw {asked} logins, want at most 4")

    # An anonymous account accepts any user name, so the list of admin users goes by the
    # account the MySQL server chose. The account takes over other logins from this host,
    # so it exists for one request only.
    connection = pymysql.connect(host="mysqld", user="auth_dba", password=PASSWORD, autocommit=True)
    with connection.cursor() as cursor:
        cursor.execute("SELECT SUBSTRING_INDEX(USER(), '@', -1)")
        host = cursor.fetchone()[0]
        cursor.execute(f"CREATE USER ''@'{host}' IDENTIFIED BY 'anonymous-password-1'")
        try:
            masked = call("GET", "/0.1.0/ttl-purge/status", "auth_admin", password="anonymous-password-1")
            plain = pk_read("auth_table", password="anonymous-password-1")
        finally:
            cursor.execute(f"DROP USER ''@'{host}'")
    connection.close()
    expect("an anonymous account under an admin's name", masked, 401)
    expect("an anonymous account under a user's name has no grants", plain, 401)
    time.sleep(4.5)
    expect("the admin user after the anonymous account is gone",
           call("GET", "/0.1.0/ttl-purge/status", "auth_admin"), [200, 404, 503])

    print(f"{checks} checks, {len(failures)} failed")
    for failure in failures:
        print("FAILED", failure)
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
