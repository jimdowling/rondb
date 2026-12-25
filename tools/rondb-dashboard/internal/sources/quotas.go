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
	"time"

	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/mgm"
)

// Quotas reads the limits from one management server, the first that answers,
// and the use from ndbinfo.
func (l *Live) Quotas(ctx context.Context, usage bool) (*QuotaSample, error) {
	start := time.Now()
	s := &QuotaSample{}
	if _, err := l.anyManagement(ctx, func(addr string) (err error) {
		s.Databases, err = mgm.Quotas(ctx, addr, mgm.Database)
		if err != nil {
			return err
		}
		s.Users, err = mgm.Quotas(ctx, addr, mgm.User)
		if err != nil {
			// A cluster can have the one kind and not the other.
			s.Users, s.UsersError = nil, message(err)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if usage || len(s.Databases) > 0 {
		if err := l.mysql.quotaUsage(ctx, s); err != nil {
			s.UsageError = message(err)
		}
	}
	s.Time, s.Took = time.Now(), time.Since(start)
	return s, nil
}

// anyManagement calls f for one management server after the other until it
// succeeds, and returns the address of that server.
func (l *Live) anyManagement(ctx context.Context, f func(addr string) error) (string, error) {
	err := errors.New("no management server is known")
	for _, e := range l.mgmds.endpoints(ctx) {
		if e.addr == "" {
			err = errors.New(e.err)
			continue
		}
		if err = f(e.addr); err == nil {
			return e.addr, nil
		}
		if ctx.Err() != nil {
			break
		}
	}
	return "", err
}

func (l *Live) ChangeQuota(ctx context.Context, kind mgm.Kind, name string, before, after *mgm.Limits) error {
	// The protocol cannot compare and change in one step. This keeps the
	// users of the dashboard apart, not somebody with ndb_mgm.
	l.changing.Lock()
	defer l.changing.Unlock()
	var now *mgm.Limits
	addr, err := l.anyManagement(ctx, func(addr string) error {
		all, err := mgm.Quotas(ctx, addr, kind)
		now = nil
		for _, q := range all {
			if q.Name == name {
				now = &q.Limits
			}
		}
		return err
	})
	if err != nil {
		return err
	}
	if (now == nil) != (before == nil) || now != nil && *now != *before {
		return ErrChanged
	}
	// Only one server is asked: a request without an answer may have worked.
	switch {
	case after == nil && before == nil:
		return nil
	case after == nil:
		return mgm.DropQuota(ctx, addr, kind, name)
	case before == nil:
		return mgm.CreateQuota(ctx, addr, kind, mgm.Quota{Name: name, Limits: *after})
	}
	return mgm.AlterQuota(ctx, addr, kind, name, *before, *after)
}

func (t *mysqlTier) quotaUsage(ctx context.Context, s *QuotaSample) error {
	return t.ndbinfo(ctx, func(_ string, c *sql.Conn) (err error) {
		missing := map[string]string{}
		s.LimitsOn, s.LimitsOff = 0, 0
		if _, err = table(ctx, c, missing, "config_values", func(r *sql.Rows, _ *struct{}) error {
			var node int
			var value string
			err := r.Scan(&node, &value)
			if value == "1" || value == "true" {
				s.LimitsOn++
			} else {
				s.LimitsOff++
			}
			return err
		}); err != nil {
			return err
		}
		groups, err := table(ctx, c, missing, "database_usage", func(r *sql.Rows, v *DatabaseUsage) error {
			var group int
			return r.Scan(&v.Database, &group, &v.Memory, &v.Disk)
		})
		if err != nil {
			return err
		}
		s.Usage = fullest(groups)
		on, err := table(ctx, c, missing, "user_rate_limits", func(r *sql.Rows, v *bool) error { return r.Scan(v) })
		if err != nil {
			return err
		}
		s.MySQLUsersOff = len(on) == 1 && !on[0]
		for _, name := range []string{"config_values", "database_usage"} {
			if m := missing[name]; m != "" {
				s.UsageError = name + ": " + m
			}
		}
		return nil
	})
}

// fullest keeps the largest use of each database of all node groups.
func fullest(groups []DatabaseUsage) []DatabaseUsage {
	at := map[string]int{}
	out := []DatabaseUsage{}
	for _, g := range groups {
		i, ok := at[g.Database]
		if !ok {
			at[g.Database] = len(out)
			out = append(out, g)
			continue
		}
		out[i].Memory, out[i].Disk = max(out[i].Memory, g.Memory), max(out[i].Disk, g.Disk)
	}
	return out
}
