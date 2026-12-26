/*
   Copyright (c) 2026, 2026, Hopsworks and/or its affiliates.

   This program is free software; you can redistribute it and/or modify
   it under the terms of the GNU General Public License, version 2.0,
   as published by the Free Software Foundation.

   This program is designed to work with certain software (including
   but not limited to OpenSSL) that is licensed under separate terms,
   as designated in a particular file or component or in included license
   documentation.  The authors of MySQL hereby grant you an additional
   permission to link the program and your derivative works with the
   separately licensed software that they have either included with
   the program or referenced in the documentation.

   This program is distributed in the hope that it will be useful,
   but WITHOUT ANY WARRANTY; without even the implied warranty of
   MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
   GNU General Public License, version 2.0, for more details.

   You should have received a copy of the GNU General Public License
   along with this program; if not, write to the Free Software
   Foundation, Inc., 51 Franklin St, Fifth Floor, Boston, MA 02110-1301  USA
*/

package sources

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/config"
)

const (
	queryTimeout = 10 * time.Second
	tlsName      = "rondb-dashboard-mysql"
)

type mysqlTier struct {
	cfg      config.MySQL
	resolver *resolver

	mu  sync.Mutex
	dbs map[string]*sql.DB
	via string // name of the server that ndbinfo is read through
}

func newMySQLTier(c config.MySQL) (*mysqlTier, error) {
	if c.TLS.Enabled {
		t, err := clientTLS(c.TLS)
		if err != nil {
			return nil, err
		}
		if err := mysql.RegisterTLSConfig(tlsName, t); err != nil {
			return nil, err
		}
	}
	return &mysqlTier{cfg: c, resolver: newResolver(c.Tier), dbs: map[string]*sql.DB{}}, nil
}

func (t *mysqlTier) driverConfig(addr string) *mysql.Config {
	c := mysql.NewConfig()
	c.Net, c.Addr = "tcp", addr
	c.Timeout, c.ReadTimeout, c.WriteTimeout = 3*time.Second, queryTimeout, queryTimeout
	c.Logger = &mysql.NopLogger{}
	// The views of ndbinfo compute strings in this collation. With another one
	// MySQL refuses to compare them with a literal.
	c.Collation = "utf8mb4_0900_ai_ci"
	if t.cfg.TLS.Enabled {
		c.TLSConfig = tlsName
	}
	return c
}

func (t *mysqlTier) db(addr string) (*sql.DB, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if db := t.dbs[addr]; db != nil {
		return db, nil
	}
	c := t.driverConfig(addr)
	c.User = t.cfg.User
	// Read for every connection, so that a rotated password is picked up.
	err := c.Apply(mysql.BeforeConnect(func(_ context.Context, c *mysql.Config) error {
		b, err := os.ReadFile(t.cfg.PasswordFile)
		if err != nil {
			return err
		}
		c.Passwd = strings.TrimRight(string(b), "\r\n")
		return nil
	}))
	if err != nil {
		return nil, err
	}
	conn, err := mysql.NewConnector(c)
	if err != nil {
		return nil, err
	}
	db := sql.OpenDB(conn)
	db.SetMaxOpenConns(3)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(10 * time.Minute)
	t.dbs[addr] = db
	return db, nil
}

// forget closes the connections to addresses that are gone.
func (t *mysqlTier) forget(current []endpoint) {
	t.mu.Lock()
	defer t.mu.Unlock()
	keep := map[string]bool{}
	for _, e := range current {
		keep[e.addr] = true
	}
	for a, db := range t.dbs {
		if !keep[a] {
			db.Close()
			delete(t.dbs, a)
		}
	}
}

// each calls f for every server at the same time.
func (t *mysqlTier) each(ctx context.Context, f func(i int, e endpoint, conn *sql.Conn, err error)) int {
	eps := t.resolver.endpoints(ctx)
	t.forget(eps)
	parallel(len(eps), func(i int) {
		conn, err := t.conn(ctx, eps[i])
		if conn != nil {
			defer conn.Close()
		}
		f(i, eps[i], conn, err)
	})
	return len(eps)
}

func (t *mysqlTier) conn(ctx context.Context, e endpoint) (*sql.Conn, error) {
	if e.addr == "" {
		return nil, errors.New(e.err)
	}
	db, err := t.db(e.addr)
	if err != nil {
		return nil, err
	}
	return db.Conn(ctx)
}

// ndbinfo calls f with a connection to one MySQL server, the one used before
// if it still answers. f reports errors of the connection, not of a table.
func (t *mysqlTier) ndbinfo(ctx context.Context, f func(server string, conn *sql.Conn) error) error {
	eps := t.resolver.endpoints(ctx)
	t.mu.Lock()
	via := t.via
	t.mu.Unlock()
	for i, e := range eps {
		if e.name == via {
			eps[0], eps[i] = eps[i], eps[0]
		}
	}
	errs := []string{}
	for _, e := range eps {
		conn, err := t.conn(ctx, e)
		if err == nil {
			err = f(e.name, conn)
			conn.Close()
		}
		if err == nil {
			t.mu.Lock()
			t.via = e.name
			t.mu.Unlock()
			return nil
		}
		errs = append(errs, e.name+": "+message(err))
		if ctx.Err() != nil {
			break
		}
	}
	if len(errs) == 0 {
		return errors.New("no MySQL server is known")
	}
	return errors.New("no MySQL server answers: " + strings.Join(errs, "; "))
}

// table reads one of Queries. A problem of the table itself is noted in
// missing and gives no rows; only a broken connection is an error.
func table[T any](ctx context.Context, conn *sql.Conn, missing map[string]string, name string, scan func(*sql.Rows, *T) error) ([]T, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	out, err := query(ctx, conn, name, scan)
	var me *mysql.MySQLError
	switch {
	case errors.As(err, &me) && notConnected(me):
		return nil, errors.New("not connected to the data nodes")
	case errors.As(err, &me) && me.Number == serverShutdown:
		return nil, err
	case errors.As(err, &me):
		missing[name] = me.Message
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if len(out) == 0 {
		// ndbinfo gives no rows and only a note when the data nodes and the
		// MySQL server have different versions of a table.
		if w := warning(ctx, conn); w != "" {
			missing[name] = w
		}
	}
	return out, nil
}

const serverShutdown = 1053

// notConnected: the server itself answers, but has lost the cluster
// (HA_ERR_NO_CONNECTION). Another server may still have it.
func notConnected(err *mysql.MySQLError) bool {
	const getErrno, getErrmsg, getTemporaryErrmsg = 1030, 1296, 1297
	return (err.Number == getErrno || err.Number == getErrmsg || err.Number == getTemporaryErrmsg) &&
		strings.HasPrefix(err.Message, "Got ") && strings.Contains(err.Message, "error 157 ")
}

func query[T any](ctx context.Context, conn *sql.Conn, name string, scan func(*sql.Rows, *T) error) ([]T, error) {
	rows, err := conn.QueryContext(ctx, Queries[name])
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []T
	for rows.Next() {
		var v T
		if err := scan(rows, &v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func warning(ctx context.Context, conn *sql.Conn) string {
	var level, msg string
	var code int
	if err := conn.QueryRowContext(ctx, "SHOW WARNINGS").Scan(&level, &code, &msg); err != nil {
		return ""
	}
	return msg
}

func (t *mysqlTier) sample(ctx context.Context) (*NDBSample, error) {
	var s *NDBSample
	err := t.ndbinfo(ctx, func(server string, c *sql.Conn) error {
		s = &NDBSample{Time: time.Now(), Via: server, Missing: map[string]string{}}
		err := readNDB(ctx, c, s)
		s.Took = time.Since(s.Time)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s, nil
}

func readNDB(ctx context.Context, c *sql.Conn, s *NDBSample) (err error) {
	m := s.Missing
	if s.Nodes, err = table(ctx, c, m, "nodes", func(r *sql.Rows, v *NodeRow) error {
		return r.Scan(&v.NodeID, &v.Uptime, &v.Status, &v.StartPhase)
	}); err != nil {
		return err
	}
	if s.Counters, err = table(ctx, c, m, "counters", func(r *sql.Rows, v *CounterRow) error {
		return r.Scan(&v.NodeID, &v.Name, &v.Value)
	}); err != nil {
		return err
	}
	if s.ConfigNodes, err = table(ctx, c, m, "config_nodes", func(r *sql.Rows, v *ConfigNode) error {
		return r.Scan(&v.NodeID, &v.Type, &v.Hostname)
	}); err != nil {
		return err
	}
	if s.Processes, err = table(ctx, c, m, "processes", func(r *sql.Rows, v *Process) error {
		return r.Scan(&v.NodeID, &v.Type, &v.Version, &v.Name, &v.URI)
	}); err != nil {
		return err
	}
	if s.Membership, err = table(ctx, c, m, "membership", func(r *sql.Rows, v *Membership) error {
		return r.Scan(&v.NodeID, &v.Group, &v.Arbitrator, &v.ArbState, &v.ArbConnected, &v.PresidentNode)
	}); err != nil {
		return err
	}
	if s.Memory, err = table(ctx, c, m, "memoryusage", func(r *sql.Rows, v *MemoryRow) error {
		return r.Scan(&v.NodeID, &v.Type, &v.Used, &v.Total)
	}); err != nil {
		return err
	}
	if s.Resources, err = table(ctx, c, m, "resources", func(r *sql.Rows, v *ResourceRow) error {
		return r.Scan(&v.NodeID, &v.Name, &v.Reserved, &v.Used, &v.Max)
	}); err != nil {
		return err
	}
	if s.LogSpaces, err = table(ctx, c, m, "logspaces", func(r *sql.Rows, v *LogSpaceRow) error {
		return r.Scan(&v.NodeID, &v.Type, &v.Part, &v.Total, &v.Used)
	}); err != nil {
		return err
	}
	if s.CPU, err = table(ctx, c, m, "cpustat", func(r *sql.Rows, v *CPURow) error {
		return r.Scan(&v.NodeID, &v.Thread, &v.Name, &v.User, &v.System, &v.Exec, &v.Sending, &v.BufferFull)
	}); err != nil {
		return err
	}
	if s.Links, err = table(ctx, c, m, "transporters", func(r *sql.Rows, v *LinkRow) error {
		return r.Scan(&v.NodeID, &v.RemoteID, &v.Status, &v.RemoteAddress, &v.BytesSent, &v.BytesReceived,
			&v.ConnectCount, &v.Overloaded, &v.OverloadCount, &v.SlowdownCount, &v.Encrypted)
	}); err != nil {
		return err
	}
	if s.DiskPages, err = table(ctx, c, m, "diskpagebuffer", func(r *sql.Rows, v *DiskPageRow) error {
		return r.Scan(&v.NodeID, &v.Read, &v.Written, &v.DirectHits, &v.WaitQueue, &v.WaitIO, &v.LogWaits)
	}); err != nil {
		return err
	}
	if s.Restarts, err = table(ctx, c, m, "restart_info", func(r *sql.Rows, v *RestartRow) error {
		return r.Scan(&v.NodeID, &v.Status, &v.StatusInt, &v.TotalSecs)
	}); err != nil {
		return err
	}
	if s.Checkpoints, err = table(ctx, c, m, "table_distribution_status", func(r *sql.Rows, v *CheckpointRow) error {
		return r.Scan(&v.Status, &v.Tables)
	}); err != nil {
		return err
	}
	s.Certificates, err = table(ctx, c, m, "certificates", func(r *sql.Rows, v *CertificateRow) error {
		return r.Scan(&v.NodeID, &v.Name, &v.Expires)
	})
	return err
}

func (t *mysqlTier) servers(ctx context.Context) []MySQLServer {
	var mu sync.Mutex
	res := map[int]MySQLServer{}
	n := t.each(ctx, func(i int, e endpoint, c *sql.Conn, err error) {
		s := MySQLServer{Server: Server{Name: e.name, Address: e.addr}}
		if err == nil {
			err = readServer(ctx, c, &s)
		}
		if err != nil {
			s.Error = message(err)
		}
		mu.Lock()
		res[i] = s
		mu.Unlock()
	})
	return ordered(res, n)
}

func readServer(ctx context.Context, c *sql.Conn, s *MySQLServer) error {
	if err := c.QueryRowContext(ctx, Queries["version"]).Scan(&s.Version); err != nil {
		return err
	}
	_, err := query(ctx, c, "global_status", func(r *sql.Rows, _ *struct{}) error {
		var name, value string
		if err := r.Scan(&name, &value); err != nil {
			return err
		}
		n, _ := strconv.ParseInt(value, 10, 64)
		switch name {
		case "Uptime":
			s.Uptime = time.Duration(n) * time.Second
		case "Threads_connected":
			s.ThreadsConnected = n
		case "Threads_running":
			s.ThreadsRunning = n
		case "Questions":
			s.Questions = float64(n)
		}
		return nil
	})
	s.At = time.Now()
	return err
}

func (t *mysqlTier) statements(ctx context.Context) []ServerStatements {
	var mu sync.Mutex
	res := map[int]ServerStatements{}
	n := t.each(ctx, func(i int, e endpoint, c *sql.Conn, err error) {
		s := ServerStatements{Server: Server{Name: e.name, Address: e.addr}}
		if err == nil {
			err = readStatements(ctx, c, &s)
		}
		if err != nil {
			s.Error = message(err)
		}
		mu.Lock()
		res[i] = s
		mu.Unlock()
	})
	return ordered(res, n)
}

func readStatements(ctx context.Context, c *sql.Conn, s *ServerStatements) error {
	if err := c.QueryRowContext(ctx, Queries["performance_schema"]).Scan(&s.Enabled); err != nil || !s.Enabled {
		return err
	}
	var err error
	s.Rows, err = query(ctx, c, "statements", func(r *sql.Rows, v *Statement) error {
		var first, last float64
		err := r.Scan(&v.Schema, &v.Digest, &v.Text, &v.Count, &v.TotalMs, &v.MaxMs, &v.RowsExamined,
			&v.RowsSent, &v.RowsAffected, &v.Errors, &first, &last)
		v.FirstSeen, v.LastSeen = unix(first), unix(last)
		return err
	})
	if err != nil {
		return err
	}
	var since float64
	err = c.QueryRowContext(ctx, Queries["statements_total"]).Scan(&s.Total, &s.Dropped, &since)
	if since > 0 {
		s.Since = unix(since)
	}
	return err
}

func (t *mysqlTier) tables(ctx context.Context) (*TablesSample, error) {
	var s *TablesSample
	err := t.ndbinfo(ctx, func(_ string, c *sql.Conn) (err error) {
		s = &TablesSample{Time: time.Now(), Missing: map[string]string{}}
		if s.Usage, err = table(ctx, c, s.Missing, "table_memory_usage", func(r *sql.Rows, v *TableUsage) error {
			return r.Scan(&v.Database, &v.Table, &v.Memory, &v.FreeMemory, &v.DiskMemory)
		}); err != nil {
			return err
		}
		if s.Info, err = table(ctx, c, s.Missing, "table_info", func(r *sql.Rows, v *TableInfo) error {
			return r.Scan(&v.TableID, &v.ReadBackup, &v.FullyReplicated, &v.Storage, &v.Balance)
		}); err != nil {
			return err
		}
		if s.Names, err = names(ctx, c, s.Missing); err != nil {
			return err
		}
		s.Fragments, err = table(ctx, c, s.Missing, "table_fragments", func(r *sql.Rows, v *TableFragment) error {
			return r.Scan(&v.TableID, &v.Partition, &v.Fragment, &v.Primary, &v.Alive)
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s, nil
}

func names(ctx context.Context, c *sql.Conn, missing map[string]string) ([]TableName, error) {
	return table(ctx, c, missing, "dict_obj_info", func(r *sql.Rows, v *TableName) error {
		return r.Scan(&v.TableID, &v.FQName)
	})
}

func (t *mysqlTier) fragmentLoad(ctx context.Context) (*FragmentSample, error) {
	var s *FragmentSample
	missing := map[string]string{}
	err := t.ndbinfo(ctx, func(_ string, c *sql.Conn) (err error) {
		s = &FragmentSample{Time: time.Now()}
		s.Rows, err = table(ctx, c, missing, "operations_per_fragment", func(r *sql.Rows, v *FragmentRow) error {
			return r.Scan(&v.NodeID, &v.Instance, &v.TableID, &v.Fragment, &v.Name, &v.Parent, &v.Type,
				&v.Reads, &v.Inserts, &v.Updates, &v.Writes, &v.Deletes, &v.Scans, &v.ScanRowsExamined,
				&v.ScanRowsReturned, &v.KeyBytes, &v.Refs, &v.Commits)
		})
		s.Took = time.Since(s.Time)
		return err
	})
	if err != nil {
		return nil, err
	}
	if m := missing["operations_per_fragment"]; m != "" {
		return nil, errors.New("operations_per_fragment is not available: " + m)
	}
	return s, nil
}

// MaxStatements is the limit in the query "statements".
const MaxStatements = 500

const maxTransactions, maxLocks = 1000, 5000

func (t *mysqlTier) transactions(ctx context.Context) (*TransactionsSample, error) {
	var s *TransactionsSample
	err := t.ndbinfo(ctx, func(_ string, c *sql.Conn) (err error) {
		s = &TransactionsSample{Time: time.Now(), Missing: map[string]string{}}
		if s.Transactions, err = table(ctx, c, s.Missing, "cluster_transactions", func(r *sql.Rows, v *Transaction) error {
			return r.Scan(&v.NodeID, &v.Instance, &v.ID, &v.State, &v.Operations, &v.Outstanding,
				&v.InactiveSeconds, &v.ClientNodeID)
		}); err != nil {
			return err
		}
		if s.Locks, err = table(ctx, c, s.Missing, "cluster_locks", func(r *sql.Rows, v *Lock) error {
			return r.Scan(&v.NodeID, &v.Instance, &v.TableID, &v.Fragment, &v.RowID, &v.TransID, &v.Mode,
				&v.State, &v.Operation, &v.DurationMs, &v.LockNum, &v.WaitingFor)
		}); err != nil {
			return err
		}
		s.Names, err = names(ctx, c, s.Missing)
		return err
	})
	if err != nil {
		return nil, err
	}
	if len(s.Transactions) > maxTransactions {
		s.Transactions, s.Truncated = s.Transactions[:maxTransactions], true
	}
	if len(s.Locks) > maxLocks {
		s.Locks, s.Truncated = s.Locks[:maxLocks], true
	}
	return s, nil
}

func (t *mysqlTier) login(ctx context.Context, user, password string) error {
	last := errors.New("no MySQL server is known")
	for _, e := range t.resolver.endpoints(ctx) {
		if e.addr == "" {
			continue
		}
		c := t.driverConfig(e.addr)
		c.User, c.Passwd = user, password
		conn, err := mysql.NewConnector(c)
		if err != nil {
			return err
		}
		db := sql.OpenDB(conn)
		err = db.PingContext(ctx)
		if err == nil {
			// An account with an expired password can connect but not query.
			var one int
			err = db.QueryRowContext(ctx, "SELECT 1").Scan(&one)
		}
		db.Close()
		var me *mysql.MySQLError
		switch {
		case err == nil:
			return nil
		case errors.As(err, &me) && !unavailable(me.Number):
			return ErrLoginRefused
		}
		last = err
	}
	return last
}

// unavailable tells errors of the server from a refusal of the account:
// too many connections, server shutdown, host blocked.
func unavailable(code uint16) bool {
	return code == 1040 || code == 1053 || code == 1129
}

// message is an error without the noise of the Go network packages.
func message(err error) string {
	var op *net.OpError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "no answer in time"
	case errors.As(err, &op) && op.Timeout():
		return "no answer in time"
	case errors.As(err, &op) && op.Err != nil:
		return strings.TrimPrefix(op.Err.Error(), "connect: ")
	}
	return err.Error()
}

func unix(s float64) time.Time { return time.UnixMilli(int64(s * 1000)).UTC() }
