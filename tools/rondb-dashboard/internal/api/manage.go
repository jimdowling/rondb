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

package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/backup"
	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/collector"
	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/mgm"
	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/sources"
)

type quotaRow struct {
	Name   string     `json:"name"`
	Limits mgm.Limits `json:"limits"`
	Set    bool       `json:"set"`
	// Memory and Disk are what a database uses of the data node that has most
	// of it, in bytes.
	Memory collector.Num `json:"memory"`
	Disk   collector.Num `json:"disk"`
	// Locked: the limits cannot be changed here.
	Locked bool `json:"locked"`
}

// systemDatabases are not offered for a quota.
var systemDatabases = []string{"mysql", "sys", "ndbinfo", "information_schema", "performance_schema"}

// apiKey is a prefix of 16 characters, a dot and the secret. A REST server
// with RateLimit.FullAPIKey uses all of it as the name of the user.
var apiKey = regexp.MustCompile(`^([^.]{16})\..+$`)

func (s *Server) quotas(r *http.Request) (any, error) {
	st, err := s.state()
	if err != nil {
		return nil, err
	}
	if len(s.cfg.Management.Addresses) == 0 {
		return nil, errors.New("quotas are read from the management servers, and none is configured")
	}
	q, err := cached(&s.cache, r.Context(), "quotas", func(ctx context.Context) (*sources.QuotaSample, error) {
		return s.cluster.Quotas(ctx, true)
	})
	if err != nil {
		return nil, err
	}
	p := newPage(st)
	p.At = q.Time
	if q.UsersError != "" {
		p.Notes = append(p.Notes, "The limits of users cannot be read: "+q.UsersError)
	}
	rows := map[string]*quotaRow{}
	unknown := collector.Num(nan)
	if q.UsageError != "" {
		p.Notes = append(p.Notes, "What the databases use cannot be read: "+q.UsageError)
	} else {
		// A database without tables in the data nodes is not in the usage.
		unknown = 0
	}
	for _, x := range q.Databases {
		rows[x.Name] = &quotaRow{Name: x.Name, Limits: x.Limits, Set: true, Memory: unknown, Disk: unknown}
	}
	for _, u := range q.Usage {
		x := rows[u.Database]
		if x == nil {
			if slices.Contains(systemDatabases, u.Database) {
				continue
			}
			x = &quotaRow{Name: u.Database}
			rows[u.Database] = x
		}
		x.Memory, x.Disk = collector.Num(u.Memory), collector.Num(u.Disk)
	}
	databases := make([]quotaRow, 0, len(rows))
	for _, x := range rows {
		x.Locked = mgm.CheckName(mgm.Database, x.Name) != nil
		databases = append(databases, *x)
	}
	slices.SortFunc(databases, func(a, b quotaRow) int { return cmp.Compare(a.Name, b.Name) })
	users := make([]quotaRow, 0, len(q.Users))
	for _, x := range q.Users {
		row := quotaRow{Name: x.Name, Limits: x.Limits, Set: true, Locked: mgm.CheckName(mgm.User, x.Name) != nil}
		if m := apiKey.FindStringSubmatch(x.Name); m != nil {
			row.Name, row.Locked = m[1]+".***", true
		}
		users = append(users, row)
	}
	// "": not known, "on", "off", or "partly" during a rolling change
	enforced := ""
	switch {
	case q.LimitsOn > 0 && q.LimitsOff > 0:
		enforced = "partly"
	case q.LimitsOn > 0:
		enforced = "on"
	case q.LimitsOff > 0:
		enforced = "off"
	}
	return struct {
		page
		Databases  []quotaRow `json:"databases"`
		Users      []quotaRow `json:"users"`
		RateLimits string     `json:"rateLimits"`
		// MySQLUsersOff: limits of MySQL users have no effect.
		MySQLUsersOff bool   `json:"mysqlUsersOff"`
		MaxLimit      uint32 `json:"maxLimit"`
	}{p, databases, users, enforced, q.MySQLUsersOff, mgm.MaxLimit}, nil
}

func (s *Server) setQuota(user, client string, r *http.Request) (any, error) {
	var in struct {
		Kind mgm.Kind
		Name string
		// Before is what the user saw, null for no entry.
		Before *mgm.Limits
		// Either After or Remove.
		After  *mgm.Limits
		Remove bool
	}
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(&in); err != nil || in.Remove == (in.After != nil) || !errors.Is(d.Decode(&struct{}{}), io.EOF) {
		return nil, badRequest("malformed request")
	}
	if in.Kind != mgm.Database && in.Kind != mgm.User {
		return nil, badRequest("kind must be database or user")
	}
	if err := mgm.CheckName(in.Kind, in.Name); err != nil {
		return nil, badRequest(err.Error())
	}
	if apiKey.MatchString(in.Name) {
		return nil, badRequest("a name with the secret of an API key cannot be used here")
	}
	if in.After != nil {
		if err := checkLimits(in.Kind, in.Before, *in.After); err != nil {
			return nil, badRequest(err.Error())
		}
	}
	err := s.cluster.ChangeQuota(r.Context(), in.Kind, in.Name, in.Before, in.After)
	s.cache.drop("quotas")
	result := "ok"
	if err != nil {
		result = err.Error()
	}
	slog.Info("change of limits", "user", user, "client", client, "kind", in.Kind, "name", in.Name,
		"before", describe(in.Before), "after", describe(in.After), "result", result)
	return struct{}{}, err
}

func describe(l *mgm.Limits) string {
	if l == nil {
		return "none"
	}
	return fmt.Sprintf("%+v", *l)
}

// checkLimits refuses what RonDB would store and then ignore.
func checkLimits(kind mgm.Kind, before *mgm.Limits, l mgm.Limits) error {
	if before == nil {
		before = &mgm.Limits{}
	}
	switch {
	case max(l.MemoryMB, l.DiskGB, l.RatePerSec, l.TransactionRows, l.Transactions, l.ComplexQueries) > mgm.MaxLimit:
		return errors.New("a limit is too large")
	case l.MemoryMB == 1:
		return errors.New("RonDB does not enforce a memory quota of 1 MiB, the smallest is 2")
	case l == mgm.Limits{}:
		return errors.New("there is no limit in it")
	case l.ComplexQueries != before.ComplexQueries:
		return errors.New("RonDB does not limit parallel complex queries")
	case kind == mgm.User && l.Transactions != before.Transactions:
		return errors.New("RonDB does not limit the parallel transactions of a user")
	case kind == mgm.User && (l.MemoryMB != 0 || l.DiskGB != 0):
		return errors.New("a user has no quota for memory or disk")
	}
	return nil
}

func (s *Server) backups(r *http.Request) (any, error) {
	l, err := cached(&s.cache, r.Context(), "backups", s.cluster.Backups)
	if errors.Is(err, backup.ErrNoAgent) {
		return struct {
			Configured bool `json:"configured"`
		}{}, nil
	}
	if err != nil {
		return nil, err
	}
	return struct {
		Configured bool `json:"configured"`
		*backup.List
	}{true, l}, nil
}

func (s *Server) startBackup(user, client string, r *http.Request) (any, error) {
	job, err := s.cluster.StartBackup(r.Context())
	s.cache.drop("backups")
	result := "ok"
	if err != nil {
		result = err.Error()
	}
	slog.Info("start of a backup", "user", user, "client", client, "job", job, "result", strings.TrimSpace(result))
	return map[string]string{"job": job}, err
}
