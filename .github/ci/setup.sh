#!/bin/bash
# The users and tables of auth_test.py and of the hops checks, and a REST server in MySQL
# authentication mode on https://localhost:4416. setup.sh <rdrs2 binary>
set -euo pipefail
W=/work/run/rdrs; sudo mkdir -p $W /work/run/hops; sudo chown -R "$USER" /work
password="$(openssl rand -hex 16)"; (umask 077; printf '%s' "$password" > $W/password)
"$HOME/rondb-dist/bin/mysql" -S /tmp/mysql.sock -uroot <<SQL
CREATE DATABASE IF NOT EXISTS authdb;
CREATE TABLE IF NOT EXISTS authdb.t (
    id INT NOT NULL PRIMARY KEY, a INT, b INT, secret INT) ENGINE=NDB;
CREATE TABLE IF NOT EXISTS authdb.other (id INT NOT NULL PRIMARY KEY, x INT) ENGINE=NDB;
DELETE FROM authdb.t;
INSERT INTO authdb.t VALUES (1, 10, 20, 99), (2, 11, 21, 98);
DELETE FROM authdb.other;
INSERT INTO authdb.other VALUES (1, 5);
DROP TABLE IF EXISTS authdb.ring, authdb.ring_ttl;
CREATE TABLE authdb.ring (
    user_id INT NOT NULL, ring_idx INT NOT NULL DEFAULT 0, ring_meta VARBINARY(64),
    payload VARCHAR(100), n INT, PRIMARY KEY (user_id, ring_idx)
) ENGINE=NDB COMMENT='NDB_TABLE=MAX_ROWS_PER_PK=3@ring_idx@ring_meta';
CREATE TABLE authdb.ring_ttl (
    user_id INT NOT NULL, ring_idx INT NOT NULL DEFAULT 0, ring_meta VARBINARY(64),
    ts TIMESTAMP(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6), payload VARCHAR(100),
    PRIMARY KEY (user_id, ring_idx), KEY ttl_index (ts)
) ENGINE=NDB COMMENT='NDB_TABLE=TTL=3600@ts,MAX_ROWS_PER_PK=3@ring_idx@ring_meta';
CREATE TABLE IF NOT EXISTS authdb.types (
    id BIGINT UNSIGNED NOT NULL PRIMARY KEY, tiny TINYINT, small SMALLINT UNSIGNED,
    medium MEDIUMINT, big BIGINT, ratio FLOAT, score DOUBLE, price DECIMAL(10,2),
    name VARCHAR(100), raw VARBINARY(64), day DATE, at DATETIME(6), plain DATETIME,
    seen TIMESTAMP(6) NULL, yr YEAR) ENGINE=NDB;
DROP USER IF EXISTS 'auth_table'@'%', 'auth_column'@'%', 'auth_role'@'%', 'auth_reader'@'%',
    'auth_locked'@'%', 'auth_expired'@'%', 'auth_admin'@'%', 'auth_change'@'%', 'auth_dba'@'%';
CREATE USER 'auth_table'@'%' IDENTIFIED BY '${password}';
CREATE USER 'auth_column'@'%' IDENTIFIED BY '${password}';
CREATE USER 'auth_role'@'%' IDENTIFIED BY '${password}';
CREATE USER 'auth_locked'@'%' IDENTIFIED BY '${password}' ACCOUNT LOCK;
CREATE USER 'auth_expired'@'%' IDENTIFIED BY '${password}' PASSWORD EXPIRE;
CREATE USER 'auth_admin'@'%' IDENTIFIED BY '${password}';
CREATE USER 'auth_change'@'%' IDENTIFIED BY '${password}';
CREATE ROLE 'auth_reader'@'%';
GRANT SELECT, INSERT, UPDATE, DELETE ON authdb.t TO 'auth_table'@'%';
GRANT SELECT, INSERT ON authdb.ring TO 'auth_table'@'%';
GRANT SELECT, INSERT ON authdb.ring_ttl TO 'auth_table'@'%';
GRANT SELECT, INSERT, DELETE ON authdb.types TO 'auth_table'@'%';
GRANT SELECT ON authdb.ring TO 'auth_reader'@'%';
GRANT SELECT (id, a), INSERT (id, a), UPDATE (a) ON authdb.t TO 'auth_column'@'%';
GRANT SELECT ON authdb.t TO 'auth_reader'@'%';
GRANT 'auth_reader'@'%' TO 'auth_role'@'%';
SET DEFAULT ROLE 'auth_reader'@'%' TO 'auth_role'@'%';
GRANT SELECT (id, a) ON authdb.t TO 'auth_change'@'%';
CREATE USER 'auth_dba'@'%' IDENTIFIED BY '${password}';
GRANT ALL ON authdb.* TO 'auth_dba'@'%' WITH GRANT OPTION;
GRANT CREATE USER ON *.* TO 'auth_dba'@'%';
-- To count the logins the REST server makes.
GRANT SELECT ON performance_schema.accounts TO 'auth_dba'@'%';

CREATE DATABASE IF NOT EXISTS hops_serving_it;
USE hops_serving_it;
CREATE TABLE IF NOT EXISTS accounts (account_id BIGINT NOT NULL PRIMARY KEY, owner_id INT,
    plan VARCHAR(16), balance DECIMAL(12,2), opened DATE) ENGINE=NDB;
CREATE TABLE IF NOT EXISTS limits (account_id BIGINT NOT NULL PRIMARY KEY, daily_limit INT) ENGINE=NDB;
CREATE TABLE IF NOT EXISTS owners (owner_id INT NOT NULL PRIMARY KEY, country VARCHAR(2),
    region_id INT, tier INT, score DOUBLE) ENGINE=NDB;
CREATE TABLE IF NOT EXISTS regions (region_id INT NOT NULL PRIMARY KEY, region_name VARCHAR(32),
    country_id INT) ENGINE=NDB;
CREATE TABLE IF NOT EXISTS countries (country_id INT NOT NULL PRIMARY KEY,
    country_name VARCHAR(32)) ENGINE=NDB;
CREATE TABLE IF NOT EXISTS tx (account_id BIGINT NOT NULL, ts DATETIME(6) NOT NULL,
    amount DECIMAL(10,2), fee INT, tip INT, category VARCHAR(16),
    PRIMARY KEY (account_id, ts)) ENGINE=NDB;
CREATE TABLE IF NOT EXISTS visits (
    visitor VARCHAR(32) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
    ts DATETIME(6) NOT NULL, pages INT, PRIMARY KEY (visitor, ts)) ENGINE=NDB;
CREATE TABLE IF NOT EXISTS visits_ci (
    visitor VARCHAR(32) CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci NOT NULL,
    ts DATETIME(6) NOT NULL, pages INT, PRIMARY KEY (visitor, ts)) ENGINE=NDB;
CREATE TABLE IF NOT EXISTS visits_exact (
    visitor VARCHAR(32) CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin NOT NULL,
    ts DATETIME(6) NOT NULL, pages INT, PRIMARY KEY (visitor, ts)) ENGINE=NDB;
CREATE USER IF NOT EXISTS 'hops_serving_it'@'%' IDENTIFIED BY '${password}';
ALTER USER 'hops_serving_it'@'%' IDENTIFIED BY '${password}';
GRANT SELECT, INSERT, DELETE ON hops_serving_it.* TO 'hops_serving_it'@'%';
CREATE USER IF NOT EXISTS 'fsbench'@'%' IDENTIFIED BY '${password}';
ALTER USER 'fsbench'@'%' IDENTIFIED BY '${password}';
CREATE DATABASE IF NOT EXISTS fsbench;
GRANT SELECT, INSERT, UPDATE ON fsbench.* TO 'fsbench'@'%';
SQL
cd $W
openssl req -x509 -newkey rsa:2048 -nodes -days 30 -subj /CN=localhost \
    -addext subjectAltName=DNS:localhost -addext basicConstraints=critical,CA:FALSE \
    -keyout server.key -out server.crt 2>/dev/null
cat > rest_api.json <<'JSON'
{
    "REST": {"Enable": true, "ServerIP": "0.0.0.0", "ServerPort": 4416, "NumThreads": 16,
             "UploadPath": "/tmp/rdrs-uploads"},
    "RonSQL": {"NumThreads": 8},
    "RonDB": {"Mgmds": [{"IP": "127.0.0.1", "Port": 1186}], "ConnectionPoolSize": 1},
    "RonDBMetadataCluster": {"Mgmds": [{"IP": "127.0.0.1", "Port": 1186}], "ConnectionPoolSize": 1},
    "Security": {
        "TLS": {"EnableTLS": true, "CertificateFile": "/work/run/rdrs/server.crt",
                "PrivateKeyFile": "/work/run/rdrs/server.key"},
        "APIKey": {"UseHopsworksAPIKeys": false},
        "MySQLAuth": {"Enable": true, "ServerHost": "127.0.0.1", "ServerPort": 3306,
                      "CacheSoftTTLMS": 2000, "CacheHardTTLMS": 4000,
                      "MaxFailedLogins": 5, "FailedLoginWindowMS": 6000,
                      "AdminUsers": "auth_admin"}
    }
}
JSON
