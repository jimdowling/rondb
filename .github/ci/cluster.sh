#!/bin/bash
# Starts a RonDB of one data node, with a MySQL server, from the release tarball.
set -euo pipefail
R=$HOME/rondb-dist; D=$HOME/ndb; mkdir -p "$R" "$D/log" "$D/data"
curl -fsS https://repo.hops.works/master/rondb-26.10.3-linux-glibc2.28-x86_64.tar.gz |
    tar xzf - -C "$R" --strip-components=1 --wildcards --exclude='*/mysql-test' --exclude='*/docs' --exclude='*/include'
ldd "$R/bin/ndbmtd" "$R/bin/mysqld" "$R/bin/ndb_mgmd" | grep "not found" && exit 1
{
cat <<X
[NDBD DEFAULT]
NoOfReplicas=1
DataDir=$D/log
FileSystemPath=$D/data
AutomaticThreadConfig=true
NumCPUs=2
AutomaticMemoryConfig=true
TotalMemoryConfig=5G
NoOfFragmentLogParts=4
NoOfFragmentLogFiles=4
FragmentLogFileSize=64M
MaxNoOfConcurrentOperations=65536
LockPagesInMainMemory=0
[NDB_MGMD DEFAULT]
DataDir=$D/log
[NDBD]
NodeId=1
HostName=127.0.0.1
[NDB_MGMD]
NodeId=65
HostName=127.0.0.1
PortNumber=1186
X
for i in $(seq 67 90); do printf '[API]\nNodeId=%d\n' "$i"; done
} > "$D/config.ini"
cat > "$D/my.cnf" <<X
[mysqld]
basedir=$R
datadir=$D/mysql
socket=/tmp/mysql.sock
bind-address=127.0.0.1
port=3306
max-connections=512
innodb_buffer_pool_size=128M
skip-log-bin
default-time-zone="+00:00"
ndbcluster
default-storage-engine=ndbcluster
ndb-connectstring=127.0.0.1:1186
X
"$R/bin/ndb_mgmd" -f "$D/config.ini" --configdir="$D" --initial
sleep 2
"$R/bin/ndbmtd" --ndb-connectstring=127.0.0.1:1186 --initial
"$R/bin/ndb_waiter" -c 127.0.0.1:1186 -t 600 | tail -1
"$R/bin/mysqld" --defaults-file="$D/my.cnf" --initialize-insecure
nohup "$R/bin/mysqld" --defaults-file="$D/my.cnf" > "$D/mysqld.log" 2>&1 &
for i in $(seq 120); do "$R/bin/mysql" -S /tmp/mysql.sock -uroot -e "select version()" 2>/dev/null && break; sleep 1; done
"$R/bin/mysql" -S /tmp/mysql.sock -uroot -e "show engines" | grep -i ndbcluster
"$R/bin/ndb_mgm" -c 127.0.0.1:1186 -e show | sed -n 1,14p
