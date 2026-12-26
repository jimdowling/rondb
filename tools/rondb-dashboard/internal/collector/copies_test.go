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
	"slices"
	"testing"
	"time"

	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/config"
	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/sources"
)

func (f *fake) Sync(context.Context) []sources.SyncServer { return f.sync }
func (f *fake) TTL(context.Context) []sources.TTLServer   { return f.ttl }

// copies is a cluster in which lakeSync copies d.t. RonDB is at checkpoint
// 1000 at the start and completes one every 2 seconds.
type copies struct {
	*fake
	c     *Collector
	start time.Time
	table *sources.SyncTable
}

func newCopies(t config.SyncTable) *copies {
	f, c := newFake()
	c.cfg.REST = config.Tier{Addresses: []string{"r:1"}, Expected: 1}
	c.cfg.LakeSync = config.LakeSync{Tier: config.Tier{Addresses: []string{"l:1"}, Expected: 1}, Tables: []config.SyncTable{t}}
	f.frags = []sources.FragmentRow{{NodeID: 1, TableID: 9, Name: "d/def/t"}, {NodeID: 2, TableID: 9, Name: "d/def/t"}}
	return &copies{f, c, f.at, &sources.SyncTable{Watermark: 1000}}
}

func (x *copies) gci() float64 { return 1000 + x.at.Sub(x.start).Seconds()/2 }

func (x *copies) run(d time.Duration, each func()) SyncTable {
	var out SyncTable
	for end := x.at.Add(d); x.at.Before(end); {
		if each != nil {
			each()
		}
		x.at = x.at.Add(Interval)
		m := &sources.SyncMetrics{Epochs: x.gci(), CapturedGCI: x.gci(), CapturedAt: x.at, Subscribed: true, Ready: true, Leading: true,
			Tables: map[string]sources.SyncTable{"d.t": *x.table}}
		x.sync = []sources.SyncServer{{Server: sources.Server{Name: "l-0", Address: "a"}, Metrics: m}}
		x.c.Sample(context.Background())
		if int(x.at.Sub(x.start).Seconds())%30 == 0 {
			x.c.SampleTTL(context.Background())
		}
		if int(x.at.Sub(x.start).Seconds())%60 == 0 {
			x.c.SampleFragments(context.Background())
		}
		out = x.c.State().Sync[0]
	}
	return out
}

func (x *copies) insert(n float64) {
	for i := range x.frags {
		x.frags[i].Inserts += n
		x.frags[i].Commits += n
	}
}

func (x *copies) remove(n float64) {
	for i := range x.frags {
		x.frags[i].Deletes += n
	}
}

func (x *copies) commit() { x.table.Watermark, x.table.LastCommit = x.gci()-3, x.at }

func TestCopyOfATableWithoutWritesIsCurrent(t *testing.T) {
	x := newCopies(config.SyncTable{Database: "d", Table: "t", Mode: "append"})
	// The first look at the writes is a minute after the watermark.
	if s := x.run(10*time.Minute, nil); s.State != SyncUnknown || s.Delay < 500 {
		t.Errorf("writes before the start: %+v", s)
	}
	x.commit()
	s := x.run(40*time.Minute, nil)
	if s.State != SyncCurrent || s.Delay != 0 || s.Unsure {
		t.Errorf("%+v", s)
	}
}

func TestCopyFollowsAndGetsLate(t *testing.T) {
	x := newCopies(config.SyncTable{Database: "d", Table: "t", Mode: "append"})
	x.run(3*time.Minute, nil)
	s := x.run(10*time.Minute, func() {
		x.insert(100)
		if x.at.Sub(x.start)%time.Minute == 0 {
			x.commit()
		}
	})
	if s.State != SyncFollowing || s.Delay < 6 || s.Delay > 70 {
		t.Errorf("with commits: %+v", s)
	}
	s = x.run(3*time.Minute, func() { x.insert(100) })
	if s.State != SyncFollowing {
		t.Errorf("3 minutes without a commit: %+v", s)
	}
	s = x.run(7*time.Minute, func() { x.insert(100) })
	// One replica counts: 100 rows every 10 seconds, in the samples after the watermark.
	if s.State != SyncLate || s.Delay < 600 || s.Delay > 670 || s.Waiting < 5000 || s.Waiting > 6700 {
		t.Errorf("10 minutes without a commit: %+v", s)
	}
	if !has(x.c.State().Findings, "sync-late", "d.t") {
		t.Errorf("no finding: %+v", x.c.State().Findings)
	}
	x.commit()
	s = x.run(2*time.Minute, nil)
	if s.State != SyncCurrent {
		t.Errorf("after a commit: %+v", s)
	}
}

func TestFirstWriteAfterALongTimeIsNotLate(t *testing.T) {
	x := newCopies(config.SyncTable{Database: "d", Table: "t", Mode: "append"})
	x.run(2*time.Minute, nil)
	x.commit()
	x.run(40*time.Minute, nil)
	x.insert(4)
	s := x.run(90*time.Second, nil)
	if s.State != SyncFollowing || s.Delay < 30 || s.Delay > 150 || s.Waiting != 4 {
		t.Errorf("%+v", s)
	}
	if s = x.run(6*time.Minute, nil); s.State != SyncLate {
		t.Errorf("not copied: %+v", s)
	}
}

func TestRolledBackWritesDoNotWait(t *testing.T) {
	x := newCopies(config.SyncTable{Database: "d", Table: "t", Mode: "append"})
	x.run(2*time.Minute, nil)
	x.commit()
	s := x.run(10*time.Minute, func() {
		for i := range x.frags {
			x.frags[i].Inserts += 10
		}
	})
	if s.State != SyncCurrent || s.Waiting != 0 {
		t.Errorf("%+v", s)
	}
}

func TestLakeSyncDoesNotAnswer(t *testing.T) {
	x := newCopies(config.SyncTable{Database: "d", Table: "t", Mode: "append"})
	x.run(2*time.Minute, nil)
	x.commit()
	x.run(3*time.Minute, nil)
	at := x.c.State().SyncAt
	x.sync = []sources.SyncServer{{Server: sources.Server{Name: "l-0", Address: "a", Error: "refused"}}}
	for range 5 {
		x.step(x.c)
	}
	st := x.c.State()
	if s := st.Sync[0]; s.State != SyncUnknown || s.Delay == s.Delay || !st.SyncAt.Equal(at) {
		t.Errorf("%+v at %v", s, st.SyncAt)
	}
	if st.Topology.LakeSync.Ready != 0 || !slices.ContainsFunc(st.Findings, func(f Finding) bool { return f.Rule == "lakesync" && f.Severity == Warning }) {
		t.Errorf("%+v", st.Findings)
	}
}

func TestWriteInTheMinuteOfTheWatermarkIsUnsure(t *testing.T) {
	x := newCopies(config.SyncTable{Database: "d", Table: "t", Mode: "append"})
	x.run(5*time.Minute, nil)
	x.insert(1)
	x.run(30*time.Second, nil)
	x.table.Watermark = x.gci()
	if s := x.run(10*time.Minute, nil); s.State != SyncCurrent || !s.Unsure {
		t.Errorf("%+v", s)
	}
}

// A node that starts copies its fragments, which it counts as inserts.
func TestRestartOfANodeIsNoWrite(t *testing.T) {
	x := newCopies(config.SyncTable{Database: "d", Table: "t", Mode: "append"})
	x.run(3*time.Minute, nil)
	x.commit()
	x.ndb.Nodes[1].Uptime, x.ndb.Nodes[1].Status = 0, "STARTING"
	x.frags[1].Inserts = 1e6
	x.run(2*time.Minute, nil)
	x.ndb.Nodes[1].Status = "STARTED"
	x.frags[1].Inserts = 2e6
	if s := x.run(4*time.Minute, nil); s.State != SyncCurrent || s.Waiting != 0 {
		t.Errorf("%+v", s)
	}
	x.insert(3)
	if s := x.run(10*time.Minute, nil); s.State != SyncLate || s.Waiting != 3 {
		t.Errorf("after a write: %+v", s)
	}
}

func TestDeletesOfTheTTLAreNotWaiting(t *testing.T) {
	for _, v := range []struct {
		mode, deletes string
		late          bool
	}{{"append", "", false}, {"append", "record", true}, {"append", "ignore", false}, {"mirror", "", true}} {
		x := newCopies(config.SyncTable{Database: "d", Table: "t", Mode: v.mode, Deletes: v.deletes})
		x.ttl = []sources.TTLServer{{Server: sources.Server{Name: "r"}, State: "running", Tables: []sources.TTLTable{{Database: "d", Table: "t"}}}}
		if s := x.run(12*time.Minute, func() { x.remove(5) }); (s.State == SyncLate) != v.late {
			t.Errorf("%+v: %+v", v, s)
		}
	}
}

func TestFailingCopy(t *testing.T) {
	x := newCopies(config.SyncTable{Database: "d", Table: "t", Mode: "append"})
	x.run(time.Minute, nil)
	s := x.run(7*time.Minute, func() {
		x.insert(1)
		if x.at.Sub(x.start)%time.Minute == 0 {
			x.table.Errors++
		}
	})
	if s.State != SyncFailing || !has(x.c.State().Findings, "sync", "d.t") {
		t.Errorf("%+v %+v", s, x.c.State().Findings)
	}
	x.at = x.at.Add(time.Second)
	x.commit()
	x.at = x.at.Add(-time.Second)
	if s = x.run(20*time.Second, nil); s.State == SyncFailing {
		t.Errorf("after a commit: %+v", s)
	}
}

func TestFirstLoadIsNoGap(t *testing.T) {
	x := newCopies(config.SyncTable{Database: "d", Table: "t", Mode: "append"})
	x.table.Watermark = 0
	if s := x.run(time.Minute, nil); s.State != SyncLoading || s.Delay == s.Delay {
		t.Errorf("%+v", s)
	}
	x.commit()
	x.table.Gaps = 1
	if s := x.run(time.Minute, nil); s.LastGap != nil {
		t.Errorf("first load: %+v", s)
	}
	x.table.Gaps = 2
	if s := x.run(time.Minute, nil); s.LastGap == nil {
		t.Errorf("gap: %+v", s)
	}
}

func TestTheLeaderKnowsTheWatermark(t *testing.T) {
	_, c := newFake()
	now := time.Unix(1_800_000_000, 0)
	server := func(name string, leads bool, watermark, errors float64) sources.SyncServer {
		return sources.SyncServer{Server: sources.Server{Name: name}, Metrics: &sources.SyncMetrics{Leading: leads, CapturedGCI: 100, CapturedAt: now,
			Tables: map[string]sources.SyncTable{"d.t": {Watermark: watermark, Errors: errors}}}}
	}
	c.observeSync(now, []sources.SyncServer{server("a", false, 90, 0), server("b", true, 50, 0)}, map[string]float64{})
	s := c.observeSync(now, []sources.SyncServer{server("a", false, 90, 1), server("b", true, 50, 0)}, map[string]float64{})[0]
	if want := now.Add(-100 * time.Second); !s.Upto.Equal(want) || !s.About || s.State == SyncFailing {
		t.Errorf("%+v, want up to %v", s, want)
	}
	if s = c.observeSync(now, []sources.SyncServer{server("a", false, 90, 1), server("b", true, 0, 0)}, map[string]float64{})[0]; s.State == SyncLoading {
		t.Errorf("a new leader that has not read the table yet: %+v", s)
	}
}

func TestTimeOfACheckpoint(t *testing.T) {
	s, at := newSyncState(), time.Unix(1000, 0)
	s.sawGCI(100, at)
	s.sawGCI(110, at.Add(40*time.Second))
	for gci, want := range map[float64]time.Duration{100: 0, 105: 20 * time.Second, 110: 40 * time.Second, 120: 40 * time.Second, 90: -20 * time.Second} {
		if got, about := s.timeOf(gci); !got.Equal(at.Add(want)) || about != (gci < 100) {
			t.Errorf("%v: %v %v", gci, got.Sub(at), about)
		}
	}
	s.sawGCI(5, at.Add(time.Minute))
	if len(s.gcis) != 1 {
		t.Errorf("a cluster that was set up anew: %v", s.gcis)
	}
}

func TestWindows(t *testing.T) {
	w, at := newWindows(), time.Unix(1_800_000_000, 0)
	step := func(server, address string, alive float64, values map[string]float64) {
		at = at.Add(30 * time.Second)
		w.observe(at, server, address, alive, values)
	}
	check := func(what, key string, want float64) {
		t.Helper()
		if got := w.sum(at, key, time.Hour); got != want {
			t.Errorf("%s: %v, want %v", what, got, want)
		}
	}
	step("a", "1", 10, map[string]float64{"x": 1000})
	check("first sight", "x", 0)
	step("a", "1", 11, map[string]float64{"x": 1010, "new": 7})
	check("growth", "x", 10)
	check("a new table", "new", 7)
	step("b", "1", 5, map[string]float64{"x": 500})
	check("another server", "x", 10)
	step("a", "1", 1, map[string]float64{"x": 2000})
	check("a restart that has overtaken the old value", "x", 2010)
	step("a", "2", 5, map[string]float64{"x": 2001})
	check("another address", "x", 4011)
	step("a", "2", 6, map[string]float64{"x": 1})
	check("only this counter began anew", "x", 4012)

	at = at.Add(20 * time.Minute)
	w.observe(at, "a", "2", 7, map[string]float64{"x": 201})
	check("after a gap", "x", 4212)
	if got := w.sum(at, "x", 5*time.Minute); got < 40 || got > 60 {
		t.Errorf("the rows of 20 minutes are in the last 5: %v", got)
	}
	if w.gap(at) == "" {
		t.Error("the gap is not named")
	}

	// A day later the sum is right, and little is stored.
	for i := range 2 * 24 * 60 {
		at = at.Add(time.Minute)
		w.observe(at, "a", "2", 8, map[string]float64{"x": 201 + 3*float64(i+1)})
	}
	if got := w.sum(at, "x", windowsKept); got < 3*1440-45 || got > 3*1440+45 {
		t.Errorf("24 hours: %v", got)
	}
	check("an hour", "x", 180)
	if n := len(w.rows["x"]); n > 200 {
		t.Errorf("%d entries", n)
	}
	s := w.series(at, "x", 24*time.Hour, 15*time.Minute)
	if v := s.Values["rows"]; len(v) != 96 || v[0] != 45 || v[95] != 45 {
		t.Errorf("%v", v)
	}
	// A burst counts for 24 hours, also when it is at the end of a stored step.
	b, noon := newWindows(), time.Unix(1_800_000_000, 0).Truncate(24*time.Hour)
	b.add(noon.Unix()/60+14, "x", 1000)
	for m := 15; m < 24*60; m++ {
		b.add(noon.Unix()/60+int64(m), "x", 0)
	}
	if got := b.sum(noon.Add(24*time.Hour+5*time.Minute), "x", windowsKept); got != 1000 {
		t.Errorf("a burst 23:51 ago: %v", got)
	}

	// A day without samples is spread, in few steps.
	at = at.Add(23 * time.Hour)
	w.observe(at, "a", "2", 9, map[string]float64{"x": 201 + 3*2880 + 1380})
	if got := w.sum(at, "x", time.Hour); got < 59 || got > 61 {
		t.Errorf("an hour of the gap: %v", got)
	}
	if n := len(w.rows["x"]); n > 200 {
		t.Errorf("%d entries", n)
	}
	w.forget(at.Add(25 * time.Hour))
	if len(w.rows)+len(w.servers) != 0 {
		t.Errorf("not forgotten: %v", w)
	}
}

func TestTTL(t *testing.T) {
	f, c := newFake()
	c.cfg.REST = config.Tier{Addresses: []string{"r:1"}, Expected: 2}
	server := func(name, state string, rows float64) sources.TTLServer {
		return sources.TTLServer{Server: sources.Server{Name: name, Address: name}, State: state, Rounds: 1,
			Tables: []sources.TTLTable{{Database: "d", Table: "t", TTLSeconds: 60, Rows: rows}}}
	}
	step := func(s ...sources.TTLServer) TTL {
		f.at, f.ttl = f.at.Add(ttlInterval), s
		c.SampleTTL(context.Background())
		return c.TTL("d", "t", time.Hour, time.Minute)
	}
	step(server("a", "running", 100), server("b", "running", 50))
	x := step(server("a", "running", 130), server("b", "running", 55))
	if len(x.Tables) != 1 || x.Tables[0].Removed.Hour != 35 || x.Removed.Hour != 35 || x.Tables[0].Total != 185 {
		t.Errorf("%+v", x)
	}
	// One server that does not answer hides nothing that the other one says.
	x = step(server("a", "running", 140), sources.TTLServer{Server: sources.Server{Name: "b", Address: "b", Error: "no"}})
	if x.Removed.Hour != 45 || len(x.Tables) != 1 || len(x.Notes) != 1 {
		t.Errorf("%+v", x)
	}
	for state, want := range map[string]bool{"disabled": true, "outside_window": false, "paused": false, "running": false} {
		step(server("a", state, 140))
		if got, _ := c.ttlStopped(); (len(got) > 0) != want {
			t.Errorf("%s: %+v", state, got)
		}
	}
}

func has(l []Finding, rule, subject string) bool {
	for _, f := range l {
		if f.Rule == rule && f.Subject == subject {
			return true
		}
	}
	return false
}
