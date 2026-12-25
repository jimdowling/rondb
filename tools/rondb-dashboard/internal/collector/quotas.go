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

package collector

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/sources"
)

const (
	quotaInterval = 30 * time.Second
	quotaWarning  = 90
	// RonDB refuses writes from 115% of a quota on, until the use is down to
	// 105% (SET_QUOTA_EXCEED_LIMIT, RELEASE_QUOTA_EXCEED_LIMIT in DBTC).
	quotaRefused = 115
	// quotasShown limits the findings: a cluster can have thousands of
	// databases.
	quotasShown = 10
)

// runQuotas reads the quotas for the findings. The page reads them itself.
func (c *Collector) runQuotas(ctx context.Context) {
	p := pace{base: quotaInterval, current: quotaInterval}
	for {
		wait := p.next(c.SampleQuotas(ctx))
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// SampleQuotas reads the quotas once and returns how long that took.
func (c *Collector) SampleQuotas(ctx context.Context) time.Duration {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	s, err := c.cluster.Quotas(ctx, false)
	if errors.Is(ctx.Err(), context.Canceled) {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	msg := ""
	if err != nil {
		if msg = err.Error(); c.quotas.Error == "" {
			slog.Warn("quotas cannot be read", "error", err)
		}
		c.quotas = update(c.quotas, c.now(), false, nil, msg, quotaInterval)
		return 0
	}
	c.quotas = update(c.quotas, c.now(), s.UsageError == "", s, s.UsageError, quotaInterval)
	return s.Took
}

// fullQuotas returns the databases that have used up their quota, or almost,
// and when that was read. They do not make the cluster unhealthy: a quota
// that stops a database does what it is for.
func (c *Collector) fullQuotas() ([]Finding, time.Time) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.quotas.Data == nil {
		return nil, time.Time{}
	}
	usage := map[string]sources.DatabaseUsage{}
	for _, u := range c.quotas.Data.Usage {
		usage[u.Database] = u
	}
	var full, almost []Finding
	for _, q := range c.quotas.Data.Databases {
		u := usage[q.Name]
		for _, x := range []struct {
			what        string
			used, quota float64
		}{{"memory", u.Memory, float64(q.MemoryMB) * (1 << 20)}, {"disk", u.Disk, float64(q.DiskGB) * (1 << 30)}} {
			if x.quota == 0 || x.used < quotaWarning*x.quota/100 {
				continue
			}
			f := Finding{Rule: "quota", Subject: q.Name + " " + x.what, Severity: Info, Page: "quotas",
				Title: "Database " + q.Name + " has almost used up its " + x.what + " quota",
				Value: fmt.Sprintf("%.0f%% used", 100*x.used/x.quota), Limit: fmt.Sprintf("limit: %d%%", quotaWarning),
				Action: fmt.Sprintf("From %d%% on writes to it fail. Raise the quota or delete data. Memory counts in whole pages, so only pages that become empty lower the use.", quotaRefused)}
			if x.used >= x.quota {
				f.Title = "Database " + q.Name + " has used up its " + x.what + " quota"
				full = append(full, f)
			} else {
				almost = append(almost, f)
			}
		}
	}
	all := append(full, almost...)
	if n := len(all) - quotasShown; n > 0 {
		all = append(all[:quotasShown:quotasShown], Finding{Rule: "quota", Subject: "more", Severity: Info, Page: "quotas",
			Title: fmt.Sprintf("%d more databases have used up their quota, or almost", n), Action: "The page has all of them."})
	}
	return all, c.quotas.At
}
