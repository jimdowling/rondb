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
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/config"
	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/sources"
)

const (
	defaultLate = 300 * time.Second
	// failingFor: lakeSync tries a table again after at most a minute.
	failingFor = 3 * time.Minute
	// captureStalled: RonDB completes a global checkpoint every 2 seconds.
	captureStalled = time.Minute
	gciTime        = 2 * time.Second
	// newCluster is the fall of the checkpoint number that is taken for
	// another cluster.
	newCluster = 100
	gapShown   = time.Hour
	syncShown  = 10 // findings about tables
)

// States of a table that is copied to Iceberg.
const (
	SyncCurrent   = "current"   // nothing was written since the watermark
	SyncFollowing = "following" // changes wait, for less than the limit
	SyncLate      = "late"
	SyncFailing   = "failing" // commits fail
	SyncLoading   = "loading" // before the first commit
	// SyncUnknown: the dashboard has not seen all writes since the watermark,
	// or lakeSync does not answer.
	SyncUnknown = "unknown"
)

// SyncTable is how far the copy of a table is.
type SyncTable struct {
	Name   string `json:"name"` // database.table
	Mode   string `json:"mode"`
	Target string `json:"target"`
	State  string `json:"state"`
	// Delay is how long the oldest write waits in seconds, 0 when the table is
	// current. About is set when the time of the watermark is an estimate.
	Delay Num  `json:"delay"`
	About bool `json:"about"`
	// Unsure is set when the table was written in the same minute as the
	// watermark: whether before or after it is not known.
	Unsure bool `json:"unsure"`
	// Upto is the time of the watermark.
	Upto *time.Time `json:"upto"`
	// Waiting is about the number of writes since the watermark. lakeSync
	// copies fewer rows when one transaction writes a row several times.
	Waiting    float64    `json:"waiting"`
	Copied     Windows    `json:"copied"`
	LastCommit *time.Time `json:"lastCommit"`
	Commits    float64    `json:"commits"`
	Errors     float64    `json:"errors"`
	AsNull     float64    `json:"asNull"`
	// LastGap is when changes were last seen to be missing in the copy.
	LastGap *time.Time `json:"lastGap"`
	// failing is since when the commits fail.
	failing time.Time
}

type gciAt struct {
	gci float64
	at  time.Time
}

// syncState is only used by the sampling goroutine.
type syncState struct {
	gcis   []gciAt // ascending
	copied *windows
	last   map[string]syncCounters // by server and table
	tables map[string]*syncTrouble
}

type syncCounters struct {
	errors, gaps, watermark float64
	at                      time.Time
}

type syncTrouble struct {
	// first and last failure since the last commit
	first, last, gap time.Time
}

func newSyncState() *syncState {
	return &syncState{copied: newWindows(), last: map[string]syncCounters{}, tables: map[string]*syncTrouble{}}
}

// sawGCI remembers when RonDB was at a global checkpoint.
func (s *syncState) sawGCI(gci float64, at time.Time) {
	if gci == 0 || at.IsZero() {
		return
	}
	if n := len(s.gcis); n > 0 {
		last := s.gcis[n-1]
		if gci < last.gci-newCluster {
			s.gcis = nil
		} else if gci <= last.gci || !at.After(last.at) {
			return
		}
	}
	s.gcis = append(s.gcis, gciAt{gci, at})
	if len(s.gcis) > 0 && at.Sub(s.gcis[0].at) > windowsKept+time.Hour {
		i := sort.Search(len(s.gcis), func(i int) bool { return at.Sub(s.gcis[i].at) <= windowsKept })
		s.gcis = append([]gciAt(nil), s.gcis[i:]...)
	}
}

// timeOf returns when RonDB completed a global checkpoint. about is set when
// that was before the first sample.
func (s *syncState) timeOf(gci float64) (at time.Time, about bool) {
	n := len(s.gcis)
	if n == 0 {
		return time.Time{}, true
	}
	i := sort.Search(n, func(i int) bool { return s.gcis[i].gci >= gci })
	switch {
	case i == n:
		return s.gcis[n-1].at, false
	case i == 0 && s.gcis[0].gci > gci:
		return s.gcis[0].at.Add(-time.Duration((s.gcis[0].gci - gci) * float64(gciTime))), true
	case s.gcis[i].gci == gci:
		return s.gcis[i].at, false
	}
	a, b := s.gcis[i-1], s.gcis[i]
	return a.at.Add(time.Duration(float64(b.at.Sub(a.at)) * (gci - a.gci) / (b.gci - a.gci))), false
}

// notKnown keeps what does not get wrong with time.
func notKnown(l []SyncTable) []SyncTable {
	out := slices.Clone(l)
	for i := range out {
		out[i].State, out[i].Delay, out[i].Waiting, out[i].Unsure = SyncUnknown, Num(nan), 0, false
	}
	return out
}

// observeSync returns nil when no server answered.
func (c *Collector) observeSync(now time.Time, servers []sources.SyncServer, values map[string]float64) []SyncTable {
	s := c.sync
	merged := map[string]sources.SyncTable{}
	led := map[string]bool{}
	newest := gciAt{}
	answered, leads := false, false
	for _, v := range servers {
		leads = leads || v.Metrics != nil && v.Metrics.Leading
	}
	for _, v := range servers {
		if v.Metrics == nil {
			continue
		}
		answered = true
		if v.Metrics.CapturedGCI > newest.gci {
			newest = gciAt{v.Metrics.CapturedGCI, v.Metrics.CapturedAt}
		}
		rows := map[string]float64{}
		for name, t := range v.Metrics.Tables {
			rows[name] = t.Rows
			// A standby only reads the Iceberg table, and later than the leader.
			commits := v.Metrics.Leading || !leads
			c.syncTrouble(now, v.Name+"\x00"+name, name, t, commits)
			x := merged[name]
			// The leader knows best, also after a rollback of the Iceberg table.
			if commits && t.Watermark > 0 {
				x.Watermark, led[name] = t.Watermark, true
			} else if !led[name] {
				x.Watermark = max(x.Watermark, t.Watermark)
			}
			x.Commits += t.Commits
			x.Errors += t.Errors
			x.AsNull += t.AsNull
			if t.LastCommit.After(x.LastCommit) {
				x.LastCommit = t.LastCommit
			}
			merged[name] = x
		}
		s.copied.observe(now, v.Name, v.Address, v.Metrics.Epochs, rows)
	}
	s.copied.forget(now)
	if !answered {
		return nil
	}
	s.sawGCI(newest.gci, newest.at)
	for k, v := range s.last {
		if now.Sub(v.at) > windowsKept {
			delete(s.last, k)
		}
	}

	known := map[string]config.SyncTable{}
	for _, t := range c.cfg.LakeSync.Tables {
		known[t.Database+"."+t.Table] = t
		if _, ok := merged[t.Database+"."+t.Table]; !ok {
			merged[t.Database+"."+t.Table] = sources.SyncTable{}
		}
	}
	out := make([]SyncTable, 0, len(merged))
	for _, name := range slices.Sorted(maps.Keys(merged)) {
		t := merged[name]
		r := SyncTable{Name: name, Mode: known[name].Mode, Target: known[name].Target, State: SyncLoading, Delay: Num(nan),
			Copied: s.copied.of(now, name), Commits: t.Commits, Errors: t.Errors, AsNull: t.AsNull}
		if !t.LastCommit.IsZero() {
			r.LastCommit = &t.LastCommit
		}
		if x := s.tables[name]; x != nil {
			if !x.gap.IsZero() && now.Sub(x.gap) < windowsKept && r.Mode != "mirror" {
				gap := x.gap
				r.LastGap = &gap
			}
			if now.Sub(x.last) < failingFor && x.last.After(t.LastCommit) {
				r.State, r.failing = SyncFailing, x.first
			}
		}
		if t.Watermark > 0 && len(s.gcis) > 0 {
			c.syncDelay(now, &r, t.Watermark, known[name].Deletes)
			values["sync."+name] = float64(r.Delay)
		}
		out = append(out, r)
	}
	return out
}

func (c *Collector) syncTrouble(now time.Time, key, table string, t sources.SyncTable, commits bool) {
	last, seen := c.sync.last[key]
	c.sync.last[key] = syncCounters{t.Errors, t.Gaps, t.Watermark, now}
	x := c.sync.tables[table]
	if x == nil {
		x = &syncTrouble{}
		c.sync.tables[table] = x
	}
	if seen && commits && t.Errors > last.errors {
		if x.last.IsZero() || !x.last.After(t.LastCommit) || now.Sub(x.last) > failingFor {
			x.first = now
		}
		x.last = now
	}
	// The first load of a table counts as a gap too.
	if seen && last.watermark > 0 && t.Gaps > last.gaps {
		x.gap = now
	}
}

// LateAfter is the delay from which on a table is late.
func (c *Collector) LateAfter() time.Duration {
	if n := c.cfg.LakeSync.LateAfterSeconds; n > 0 {
		return time.Duration(n) * time.Second
	}
	return defaultLate
}

// syncDelay compares the watermark with what was written to the table. The
// age of the watermark alone says little: lakeSync moves the one of a table
// without changes once an hour.
func (c *Collector) syncDelay(now time.Time, r *SyncTable, watermark float64, deletes string) {
	at, about := c.sync.timeOf(watermark)
	c.mu.RLock()
	defer c.mu.RUnlock()
	database, table, _ := strings.Cut(r.Name, ".")
	// What the TTL purge deletes is not copied unless that is asked for.
	ttl := c.ttl.has(database, table)
	count := r.Mode == "mirror" || deletes == "record" || deletes == "" && !ttl
	first, straddled, unsure, waiting := time.Time{}, time.Time{}, false, 0.0
	stale := now.Sub(c.heat.at) > staleAfter*c.heat.pace.current
	busy := false
	name := database + "/def/" + table
	for _, w := range c.heat.written[name] {
		n := w.commits
		if !count {
			n = min(n, w.changes)
		} else if ttl {
			n += w.deletes
		}
		if n == 0 {
			continue
		}
		busy = !stale && w.to.Equal(c.heat.at)
		if !w.to.After(at) {
			continue
		}
		if w.from.Before(at) {
			straddled = w.to
			continue
		}
		waiting += n
		if first.IsZero() {
			first = w.from
		}
	}
	// The oldest write that waits. The watermark can be much older: it stays
	// while nothing is written.
	from := at
	if first.After(at) && !first.Equal(straddled) {
		from = first
	}
	unsure = !straddled.IsZero()
	delay := max(0, now.Sub(from))
	r.Upto, r.About, r.Delay = &at, about, Num(delay.Seconds())
	state := SyncCurrent
	switch {
	case waiting > 0 && delay > c.LateAfter():
		state = SyncLate
	case waiting > 0 || busy:
		state = SyncFollowing
	case stale, c.heat.followed[name].IsZero(), at.Before(c.heat.followed[name]):
		state = SyncUnknown
	default:
		r.Delay, r.Unsure = 0, unsure
	}
	r.Waiting = waiting
	if r.State != SyncFailing {
		r.State = state
	}
}

// syncFindings: the database works without lakeSync, so nothing is critical.
func syncFindings(s *State, late time.Duration) []Finding {
	if !s.SyncAt.Equal(s.At) {
		return nil
	}
	var out []Finding
	f := func(rule, subject, severity, title, value, limit, action string) {
		out = append(out, Finding{Rule: rule, Subject: subject, Severity: severity, Page: "sync", Title: title,
			Value: value, Limit: limit, Action: action})
	}
	captures, answers := false, false
	for _, v := range *s.LakeSync.Data {
		if v.Metrics != nil {
			answers = true
			captures = captures || v.Metrics.Subscribed && s.At.Sub(v.Metrics.CapturedAt) < captureStalled
		}
	}
	if answers && !captures {
		f("sync", "capture", Warning, "lakeSync receives no changes from RonDB", "no server", "expected: 1",
			"Look at the logs of the lakeSync servers. Deletes and overwritten versions of this time will be missing in the Iceberg tables.")
	}
	tables := 0
	table := func(rule string, t SyncTable, severity, title, value, limit, action string) {
		if tables++; tables <= syncShown {
			f(rule, t.Name, severity, title, value, limit, action)
		}
	}
	limit := "limit: " + shortDuration(late)
	for _, t := range s.Sync {
		if t.State == SyncFailing && s.At.Sub(t.failing) >= late {
			table("sync", t, Warning, "The copy of "+t.Name+" to Iceberg fails", fmt.Sprintf("%.0f errors", t.Errors), "",
				"The logs of the lakeSync servers have the reason, often the catalog or the object storage. The changes wait on the volumes of the servers.")
		}
	}
	for _, t := range s.Sync {
		if t.LastGap != nil && s.At.Sub(*t.LastGap) < gapShown {
			table("sync-gap", t, Warning, "The Iceberg table of "+t.Name+" misses changes", "gap", "",
				"No lakeSync server received them. The current rows were read again; deletes and overwritten versions of that time are missing.")
		}
	}
	for _, t := range s.Sync {
		if t.State == SyncLate {
			table("sync-late", t, Info, "The copy of "+t.Name+" to Iceberg is late", shortDuration(time.Duration(float64(t.Delay)*float64(time.Second)))+" behind", limit,
				"lakeSync reports no error. Look at its CPU use and at the time that commits take.")
		}
	}
	if n := tables - syncShown; n > 0 {
		f("sync", "more", Info, fmt.Sprintf("%d more findings about the copies to Iceberg", n), "", "", "The page has all tables.")
	}
	return out
}

func shortDuration(d time.Duration) string {
	if d < 2*time.Minute {
		return fmt.Sprintf("%.0f s", d.Seconds())
	}
	return fmt.Sprintf("%.0f min", d.Minutes())
}

// Written is what was written to a table between two samples of the load per
// fragment, one replica counted.
type written struct {
	from, to time.Time
	// commits are committed changes. The other two are requests: they include
	// transactions that were rolled back, and deletes also the TTL purge.
	commits, changes, deletes float64
}

// observeWrites keeps the writes of the tables that are copied. It runs before
// observe, which remembers the counters.
func (h *heat) observeWrites(s *sources.FragmentSample, restarted map[int]bool, follow map[string]bool) {
	// What a starting node copies from the others is counted like writes.
	skip := maps.Clone(restarted)
	maps.Copy(skip, h.restarted)
	h.restarted = restarted

	type fragment struct {
		table string
		id    int
	}
	most := map[fragment]*[3]float64{} // nil: no replica that can be used
	for _, r := range s.Rows {
		if r.Parent != "" || !follow[r.Name] {
			continue
		}
		k := fragment{r.Name, r.Fragment}
		if _, ok := most[k]; !ok {
			most[k] = nil
		}
		last, seen := h.prev[fragmentCounter{r.NodeID, r.Instance, r.TableID, r.Fragment}]
		if skip[r.NodeID] || !seen && !h.nodes[r.NodeID] {
			continue
		}
		now := [4]float64{r.Inserts, r.Updates + r.Writes, r.Deletes, r.Commits}
		before := [4]float64{last.values[1], last.values[2], last.values[3], last.commits}
		for i := range now {
			// A table that is new counts in full, and so does a counter that began anew.
			if now[i] >= before[i] {
				now[i] -= before[i]
			}
		}
		v := [3]float64{now[3], now[0] + now[1], now[2]}
		if m := most[k]; m == nil || v[0]+v[2] > m[0]+m[2] {
			most[k] = &v
		}
	}
	sum := map[string]written{}
	for k, v := range most {
		if v == nil {
			h.followed[k.table] = s.Time
			continue
		}
		x := sum[k.table]
		x.commits += v[0]
		x.changes += v[1]
		x.deletes += v[2]
		sum[k.table] = x
	}
	for t, x := range sum {
		if h.followed[t].IsZero() {
			h.followed[t] = h.at
		}
		x.from, x.to = h.at, s.Time
		h.written[t] = append(h.written[t], x)
	}
	for t := range h.followed {
		if !follow[t] {
			delete(h.followed, t)
			delete(h.written, t)
		}
	}
	for t, l := range h.written {
		i := sort.Search(len(l), func(i int) bool { return s.Time.Sub(l[i].to) <= windowsKept })
		if i > 0 {
			h.written[t] = append([]written(nil), l[i:]...)
			h.followed[t] = later(h.followed[t], l[i-1].to)
		}
	}
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
