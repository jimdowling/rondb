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
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"sync"

	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/backup"
	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/config"
	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/mgm"
)

// Live reads a running cluster.
type Live struct {
	mgmds  *resolver
	mysql  *mysqlTier
	rest   *restTier
	sync   *restTier
	backup *backup.Client

	changing sync.Mutex // one change of a quota at a time
}

func NewLive(c *config.Config) (*Live, error) {
	m, err := newMySQLTier(c.MySQL)
	if err != nil {
		return nil, fmt.Errorf("mysql: %w", err)
	}
	r, err := newRESTTier(c.REST)
	if err != nil {
		return nil, fmt.Errorf("rest: %w", err)
	}
	s, err := newRESTTier(c.LakeSync.Tier)
	if err != nil {
		return nil, fmt.Errorf("lakeSync: %w", err)
	}
	return &Live{mgmds: newResolver(c.Management), mysql: m, rest: r, sync: s, backup: backup.NewClient(c.Backups.Socket)}, nil
}

func (l *Live) Management(ctx context.Context) []ManagementServer {
	eps := l.mgmds.endpoints(ctx)
	out := make([]ManagementServer, len(eps))
	parallel(len(eps), func(i int) {
		s := ManagementServer{Server: Server{Name: eps[i].name, Address: eps[i].addr, Error: eps[i].err}}
		if s.Error == "" {
			nodes, err := mgm.Status(ctx, eps[i].addr)
			s.Nodes = nodes
			s.Starting = errors.Is(err, mgm.ErrStarting)
			s.NeedsTLS = errors.Is(err, mgm.ErrNeedsTLS)
			if err != nil {
				s.Error = message(err)
			}
		}
		out[i] = s
	})
	return out
}

func (l *Live) Listen(ctx context.Context, connected func(string), event func(server, line string)) error {
	err := errors.New("no management server is known")
	for _, e := range l.mgmds.endpoints(ctx) {
		if e.addr == "" {
			continue
		}
		up := false
		err = mgm.Listen(ctx, e.addr, func() { up = true; connected(e.name) }, func(line string) { event(e.name, line) })
		if up || ctx.Err() != nil {
			return err
		}
	}
	return err
}

func (l *Live) NDB(ctx context.Context) (*NDBSample, error)       { return l.mysql.sample(ctx) }
func (l *Live) MySQL(ctx context.Context) []MySQLServer           { return l.mysql.servers(ctx) }
func (l *Live) Statements(ctx context.Context) []ServerStatements { return l.mysql.statements(ctx) }
func (l *Live) Tables(ctx context.Context) (*TablesSample, error) { return l.mysql.tables(ctx) }
func (l *Live) FragmentLoad(ctx context.Context) (*FragmentSample, error) {
	return l.mysql.fragmentLoad(ctx)
}
func (l *Live) Transactions(ctx context.Context) (*TransactionsSample, error) {
	return l.mysql.transactions(ctx)
}
func (l *Live) Login(ctx context.Context, user, password string) error {
	return l.mysql.login(ctx, user, password)
}
func (l *Live) REST(ctx context.Context) []RESTServer           { return l.rest.servers(ctx) }
func (l *Live) SlowScans(ctx context.Context) []ServerSlowScans { return l.rest.slowScans(ctx) }

func (l *Live) Backups(ctx context.Context) (*backup.List, error) { return l.backup.List(ctx) }
func (l *Live) StartBackup(ctx context.Context) (string, error)   { return l.backup.Start(ctx) }

func clientTLS(t config.TLS) (*tls.Config, error) {
	c := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: t.ServerName}
	if t.CAFile != "" {
		pem, err := os.ReadFile(t.CAFile)
		if err != nil {
			return nil, err
		}
		c.RootCAs = x509.NewCertPool()
		if !c.RootCAs.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("%s holds no certificate", t.CAFile)
		}
	}
	if t.ClientCertFile != "" {
		c.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
			cert, err := tls.LoadX509KeyPair(t.ClientCertFile, t.ClientKeyFile)
			return &cert, err
		}
	}
	return c, nil
}

func parallel(n int, f func(i int)) {
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() { f(i) })
	}
	wg.Wait()
}

func ordered[T any](m map[int]T, n int) []T {
	out := make([]T, 0, n)
	for i := range n {
		out = append(out, m[i])
	}
	return out
}
