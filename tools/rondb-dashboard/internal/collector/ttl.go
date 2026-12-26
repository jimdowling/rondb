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
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/sources"
)

const ttlInterval = 30 * time.Second

// ttlState counts the rows that the REST servers remove because of a TTL.
type ttlState struct {
	servers []sources.TTLServer
	tables  map[string]*TTLTable // by database and table
	removed *windows
	at      time.Time
}

func newTTLState() *ttlState {
	return &ttlState{tables: map[string]*TTLTable{}, removed: newWindows()}
}

func ttlKey(database, table string) string { return database + "\x00" + table }

func (t *ttlState) has(database, table string) bool { return t.tables[ttlKey(database, table)] != nil }

type TTLTable struct {
	Database string  `json:"database"`
	Table    string  `json:"table"`
	Seconds  float64 `json:"ttl"`
	Removed  Windows `json:"removed"`
	// Total is what the REST servers have counted, since their start or since
	// their purge worker began anew.
	Total float64 `json:"total"`
	// Last is when a server last finished a scan for expired rows.
	Last *time.Time `json:"last"`
	at   time.Time
}

type TTLServer struct {
	Name   string `json:"name"`
	State  string `json:"state"`
	Window string `json:"window"`
	Error  string `json:"error,omitempty"`
}

// TTL is the state of the clean-up.
type TTL struct {
	At time.Time
	// Since is when the windows began to count.
	Since   time.Time
	Servers []TTLServer
	Tables  []TTLTable
	Removed Windows
	Series  Series
	Notes   []string
}

func (c *Collector) runTTL(ctx context.Context) {
	p := pace{base: ttlInterval, current: ttlInterval}
	for {
		start := time.Now()
		c.SampleTTL(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(p.next(time.Since(start))):
		}
	}
}

// SampleTTL reads the counters of the clean-up once.
func (c *Collector) SampleTTL(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	servers := c.cluster.TTL(ctx)
	if errors.Is(ctx.Err(), context.Canceled) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now, t := c.now(), c.ttl
	t.servers, t.at = servers, now
	answered := 0
	fresh := map[string]*TTLTable{}
	for _, s := range servers {
		if s.Error != "" {
			continue
		}
		answered++
		values := map[string]float64{}
		for _, x := range s.Tables {
			k := ttlKey(x.Database, x.Table)
			values[k] = x.Rows
			v := fresh[k]
			if v == nil {
				v = &TTLTable{Database: x.Database, Table: x.Table, Seconds: x.TTLSeconds, at: now}
				fresh[k] = v
			}
			v.Total += x.Rows
			if !x.Last.IsZero() && (v.Last == nil || x.Last.After(*v.Last)) {
				last := x.Last
				v.Last = &last
			}
		}
		t.removed.observe(now, s.Name, s.Address, s.Rounds, values)
	}
	t.removed.forget(now)
	if answered > 0 {
		t.tables = fresh
	}
}

// TTL returns the clean-up, with the rows per step of the last d for one
// table, or for all when database is empty.
func (c *Collector) TTL(database, table string, d, step time.Duration) TTL {
	c.mu.RLock()
	defer c.mu.RUnlock()
	t, now := c.ttl, c.now()
	out := TTL{At: t.at, Since: t.removed.since, Servers: []TTLServer{}, Tables: []TTLTable{}}
	for _, s := range t.servers {
		out.Servers = append(out.Servers, TTLServer{s.Name, s.State, s.Window, s.Error})
		if s.More > 0 {
			out.Notes = append(out.Notes, fmt.Sprintf("%s has %d more tables with a TTL, which are not counted.", s.Name, s.More))
		}
	}
	silent, answers := []string{}, false
	for _, s := range t.servers {
		if s.Error != "" {
			silent = append(silent, s.Name)
		} else {
			answers = true
		}
	}
	if len(silent) > 0 && !t.removed.since.IsZero() {
		out.Notes = append(out.Notes, "What "+strings.Join(silent, ", ")+" removed is missing until the server answers.")
	}
	if !answers && !t.at.IsZero() {
		note := "No REST server tells what it removed."
		if !t.removed.last.IsZero() {
			note += " The last answer was at " + t.removed.last.UTC().Format("15:04:05") + " UTC."
		}
		out.Notes = append(out.Notes, note)
	}
	if gap := t.removed.gap(now); gap != "" {
		out.Notes = append(out.Notes, gap)
	}
	for k, x := range t.tables {
		v := *x
		v.Removed = t.removed.of(now, k)
		out.Tables = append(out.Tables, v)
	}
	slices.SortFunc(out.Tables, func(a, b TTLTable) int {
		return cmp.Or(strings.Compare(a.Database, b.Database), strings.Compare(a.Table, b.Table))
	})
	// Tables that were dropped meanwhile are in the sum.
	for k := range t.removed.rows {
		w := t.removed.of(now, k)
		out.Removed.Minutes5 += w.Minutes5
		out.Removed.Hour += w.Hour
		out.Removed.Day += w.Day
	}
	key := ""
	if database != "" {
		key = ttlKey(database, table)
	}
	out.Series = t.removed.series(now, key, d, step)
	return out
}

// ttlStopped returns a finding when tables have a TTL and no server removes
// the rows that have expired.
func (c *Collector) ttlStopped() ([]Finding, time.Time) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	t := c.ttl
	if len(t.tables) == 0 {
		return nil, t.at
	}
	state := ""
	for _, s := range t.servers {
		switch s.State {
		case "disabled", "stopped", "error":
			state = s.State
		default: // it works, waits for its window or for a table, or did not answer
			return nil, t.at
		}
	}
	return []Finding{{Rule: "ttl", Subject: "TTL", Severity: Warning, Page: "ttl", Title: "No REST server removes expired rows",
		Value: state, Action: "Queries do not see expired rows, but these take memory until they are removed. Turn on TTLPurge in the configuration of a REST server."}}, t.at
}
