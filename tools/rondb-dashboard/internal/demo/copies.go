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

package demo

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/config"
	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/sources"
)

var lakeSync = config.LakeSync{
	Tier: config.Tier{Addresses: []string{"lakesyncs:8080"}, Expected: 2},
	Tables: []config.SyncTable{
		{Database: "shop", Table: "orders", Mode: "append", Target: "lake.shop.orders_history"},
		{Database: "shop", Table: "stock", Mode: "mirror", Target: "lake.shop.stock"},
		{Database: "features", Table: "transactions_1", Mode: "append", Target: "lake.features.transactions_1"},
		{Database: "features", Table: "profiles_1", Mode: "mirror", Target: "lake.features.profiles_1"},
		{Database: "shop", Table: "invoices", Mode: "append", Target: "lake.shop.invoices"},
	}}

func (c *Cluster) Sync(context.Context) []sources.SyncServer {
	now := c.now()
	gci := math.Floor(now.Sub(c.start).Seconds() / 2)
	commit := now.Truncate(time.Minute).Add(-8 * time.Second)
	at := func(t time.Time) float64 { return math.Floor(t.Sub(c.start).Seconds() / 2) }
	broken := c.start.Add(9*24*time.Hour - 20*time.Minute)
	var out []sources.SyncServer
	for i := range 2 {
		s := sources.SyncServer{Server: sources.Server{Name: fmt.Sprintf("lakesync-%d", i), Address: fmt.Sprintf("10.0.5.%d:8080", i+1)}}
		m := &sources.SyncMetrics{Epochs: gci, CapturedGCI: gci, CapturedAt: now.Add(-time.Second), Subscribed: true, Ready: true,
			Leading: i == 0, LogBytes: c.level(210, 60, float64(i)) * (1 << 20), Tables: map[string]sources.SyncTable{}}
		for name, rate := range map[string]float64{"shop.orders": 1144, "shop.stock": 612, "features.transactions_1": 1342, "features.profiles_1": 0} {
			t := sources.SyncTable{Watermark: at(commit), LastCommit: commit}
			if rate == 0 {
				t.LastCommit = now.Truncate(3 * time.Minute)
				t.Watermark = at(t.LastCommit)
			}
			if i == 0 {
				t.Rows, t.Commits = c.total(rate, 1), at(commit)/30
			}
			if c.broken() && name == "shop.stock" {
				t.LastCommit, t.Watermark = broken, at(broken)
				if i == 0 {
					t.Rows = c.totalAt(broken, rate, 1)
					t.Errors = math.Floor(now.Sub(broken).Minutes())
				}
			}
			m.Tables[name] = t
		}
		m.Tables["shop.invoices"] = sources.SyncTable{}
		s.Metrics = m
		out = append(out, s)
	}
	return out
}

func (c *Cluster) TTL(context.Context) []sources.TTLServer {
	var out []sources.TTLServer
	for i := range 2 {
		x := float64(i)
		s := sources.TTLServer{Server: restServer(i), State: "running", Rounds: c.total(.1, x)}
		for _, t := range []struct {
			db, name  string
			ttl, rate float64
		}{{"shop", "carts", 7 * 86400, 6}, {"features", "transactions_1", 90 * 86400, 310}, {"audit", "sessions", 1800, 44}} {
			s.Tables = append(s.Tables, sources.TTLTable{Database: t.db, Table: t.name, TTLSeconds: t.ttl, Rows: c.total(t.rate, x+t.rate),
				Last: c.now().Add(-time.Duration(4+7*i) * time.Second)})
		}
		out = append(out, s)
	}
	return out
}
