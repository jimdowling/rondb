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
	"math"
	"strings"
	"testing"
	"time"

	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/config"
	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/mgm"
	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/sources"
)

// fake is a cluster of one node group with two replicas and three slots.
type fake struct {
	sources.Cluster
	at     time.Time
	ndbErr error
	ndb    sources.NDBSample
	mgmt   []sources.ManagementServer
	mysql  []sources.MySQLServer
	rest   []sources.RESTServer
	sync   []sources.SyncServer
	ttl    []sources.TTLServer
	frags  []sources.FragmentRow
	slow   time.Duration
}

func (f *fake) Management(context.Context) []sources.ManagementServer { return f.mgmt }
func (f *fake) MySQL(context.Context) []sources.MySQLServer           { return f.mysql }
func (f *fake) REST(context.Context) []sources.RESTServer             { return f.rest }
func (f *fake) NDB(context.Context) (*sources.NDBSample, error) {
	if f.ndbErr != nil {
		return nil, f.ndbErr
	}
	s := f.ndb
	s.Time, s.Took = f.at, f.slow
	return &s, nil
}
func (f *fake) FragmentLoad(context.Context) (*sources.FragmentSample, error) {
	return &sources.FragmentSample{Time: f.at, Rows: append([]sources.FragmentRow(nil), f.frags...)}, nil
}

func newFake() (*fake, *Collector) {
	f := &fake{at: time.Unix(1_800_000_000, 0)}
	for id := 1; id <= 3; id++ {
		f.ndb.ConfigNodes = append(f.ndb.ConfigNodes, sources.ConfigNode{NodeID: id, Type: "NDB", Hostname: "n" + itoa(id) + ".svc"})
	}
	f.ndb.Missing = map[string]string{}
	for id := 1; id <= 2; id++ {
		f.ndb.Nodes = append(f.ndb.Nodes, sources.NodeRow{NodeID: id, Uptime: 1000, Status: "STARTED"})
		f.ndb.Membership = append(f.ndb.Membership, sources.Membership{NodeID: id, Arbitrator: 65, ArbState: "ARBIT_RUN", ArbConnected: true})
		f.ndb.Counters = append(f.ndb.Counters, sources.CounterRow{NodeID: id, Name: "READS", Value: 1000})
		f.ndb.Processes = append(f.ndb.Processes, sources.Process{NodeID: id, Type: "NDB", Name: "ndbmtd", Version: "RonDB-26.10.4", URI: "ndb://10.0.0." + itoa(id)})
	}
	f.mysql = []sources.MySQLServer{{Server: sources.Server{Name: "m-0", Address: "10.0.1.1:3306"}, Version: "26.10.4-cluster"}}
	cfg := &config.Config{DataNodes: config.DataNodes{NodeGroups: 1, ActiveReplicas: 2},
		MySQL: config.MySQL{Tier: config.Tier{Addresses: []string{"m:3306"}, Expected: 1}}}
	c := New(cfg, f)
	c.now = func() time.Time { return f.at }
	return f, c
}

func (f *fake) step(c *Collector) *State {
	f.at = f.at.Add(Interval)
	for i := range f.ndb.Nodes {
		f.ndb.Nodes[i].Uptime += int64(Interval.Seconds())
	}
	c.Sample(context.Background())
	return c.State()
}

func (f *fake) reads(c *Collector) float64 {
	w := c.Window(time.Hour, func(k string) string { return k })
	v := w.Values["cluster.reads"]
	if len(v) == 0 {
		return nan
	}
	return float64(v[len(v)-1])
}

func TestThroughput(t *testing.T) {
	f, c := newFake()
	f.step(c)
	if got := f.reads(c); !math.IsNaN(got) {
		t.Errorf("a rate %v after one sample", got)
	}
	f.ndb.Counters[0].Value += 100
	f.ndb.Counters[1].Value += 300
	f.step(c)
	if got := f.reads(c); got != 40 {
		t.Errorf("%v reads per second, want 40", got)
	}

	t.Run("a restarted node is a gap", func(t *testing.T) {
		f.ndb.Nodes[1].Uptime = -5
		f.ndb.Counters[0].Value += 100
		// Already above the old value: only the uptime tells of the restart.
		f.ndb.Counters[1].Value = 5_000_000
		f.step(c)
		if got := f.reads(c); !math.IsNaN(got) {
			t.Errorf("%v reads per second", got)
		}
		f.ndb.Counters[0].Value += 50
		f.ndb.Counters[1].Value += 50
		f.step(c)
		if got := f.reads(c); got != 10 {
			t.Errorf("%v reads per second after the gap, want 10", got)
		}
	})
	t.Run("the real time between samples counts", func(t *testing.T) {
		f.at = f.at.Add(Interval)
		f.ndb.Counters[0].Value += 200
		f.step(c)
		if got := f.reads(c); got != 10 {
			t.Errorf("%v reads per second, want 10", got)
		}
	})
	t.Run("no answer is a gap", func(t *testing.T) {
		f.ndbErr = errors.New("gone")
		f.step(c)
		if got := f.reads(c); !math.IsNaN(got) {
			t.Errorf("%v reads per second", got)
		}
	})
}

func rules(s *State) string {
	var out []string
	for _, f := range s.Findings {
		out = append(out, f.Rule)
	}
	return strings.Join(out, " ")
}

func TestVerdict(t *testing.T) {
	f, c := newFake()
	if s := f.step(c); s.Verdict != Healthy || rules(s) != "" {
		t.Fatalf("%s %s", s.Verdict, rules(s))
	}
	if n := c.State().Topology.NodeGroups[0].Nodes; n[2].State != Unused {
		t.Errorf("the slot without a node is %s", n[2].State)
	}
	nodes := f.ndb.Nodes
	f.ndb.Nodes = nodes[:1]
	for i, want := range []string{Healthy, Healthy, Degraded} {
		if s := f.step(c); s.Verdict != want {
			t.Errorf("sample %d without node 2: %s, want %s", i, s.Verdict, want)
		}
	}
	if n := c.State().Topology.NodeGroups[0].Nodes; n[1].State != Down || n[2].State != Unused {
		t.Errorf("node 2 is %s and node 3 is %s", n[1].State, n[2].State)
	}
	f.ndb.Nodes = nil
	f.step(c)
	f.step(c)
	if s := f.step(c); s.Verdict != ClusterDown {
		t.Errorf("no node: %s", s.Verdict)
	}
	f.ndb.Nodes = nodes
	for i, want := range []string{ClusterDown, ClusterDown, Healthy} {
		s := f.step(c)
		if i < 2 && s.Verdict == Healthy || i == 2 && s.Verdict != want {
			t.Errorf("sample %d after the recovery: %s", i, s.Verdict)
		}
	}
}

func TestStaleDataIsUnknown(t *testing.T) {
	f, c := newFake()
	f.step(c)
	f.ndbErr = errors.New("gone")
	var s *State
	for range 5 {
		s = f.step(c)
	}
	if s.Verdict != VerdictUnknown {
		t.Errorf("verdict %s", s.Verdict)
	}
	if n := s.Topology.NodeGroups[0]; len(n.Nodes) != 0 {
		t.Errorf("shows nodes from old data: %+v", n.Nodes)
	}
}

func TestManagementServersAloneTellTheState(t *testing.T) {
	f, c := newFake()
	c.cfg.Management = config.Tier{Addresses: []string{"m:1186"}, Expected: 2}
	f.ndbErr = errors.New("gone")
	f.mgmt = []sources.ManagementServer{
		{Server: sources.Server{Name: "mgm-0", Error: "refused"}},
		{Server: sources.Server{Name: "mgm-1"}, Nodes: []mgm.Node{{ID: 1, Type: "NDB", Status: "STARTED"}, {ID: 2, Type: "NDB", Status: "NO_CONTACT"}, {ID: 3, Type: "NDB", Status: "NO_CONTACT"}}},
	}
	if s := f.step(c); s.Verdict != Degraded || rules(s) != "node-group management ndbinfo" {
		t.Errorf("%s: %s", s.Verdict, rules(s))
	}
}

func TestUpgradeIsNotAnEmptyCluster(t *testing.T) {
	f, c := newFake()
	f.step(c)
	f.ndb.Nodes, f.ndb.Missing = nil, map[string]string{"nodes": "table is being upgraded"}
	var s *State
	for range 4 {
		s = f.step(c)
	}
	if s.Verdict != VerdictUnknown {
		t.Errorf("verdict %s: %s", s.Verdict, rules(s))
	}
}

func TestRules(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		set        func(*fake, *Collector)
	}{
		{"memory below the limit", "", func(f *fake, _ *Collector) {
			f.ndb.Memory = []sources.MemoryRow{{NodeID: 1, Type: "Data memory", Used: 85, Total: 100}}
		}},
		{"memory", "data-memory", func(f *fake, _ *Collector) {
			f.ndb.Memory = []sources.MemoryRow{{NodeID: 1, Type: "Data memory", Used: 86, Total: 100}}
		}},
		{"one REDO part", "redo", func(f *fake, _ *Collector) {
			f.ndb.LogSpaces = []sources.LogSpaceRow{{NodeID: 1, Type: "REDO", Part: 0, Used: 1, Total: 100}, {NodeID: 1, Type: "REDO", Part: 1, Used: 80, Total: 100}}
		}},
		{"arbitrator", "arbitrator", func(f *fake, _ *Collector) { f.ndb.Membership[0].ArbConnected = false }},
		{"arbitrator without replicas", "", func(f *fake, c *Collector) {
			c.cfg.DataNodes.ActiveReplicas = 1
			f.ndb.Membership[0].ArbConnected = false
		}},
		{"overloaded link", "link", func(f *fake, _ *Collector) {
			f.ndb.Links = []sources.LinkRow{{NodeID: 1, RemoteID: 2, Status: "CONNECTED", ConnectCount: 1, Overloaded: true}}
		}},
		{"versions", "versions", func(f *fake, _ *Collector) { f.ndb.Processes[1].Version = "RonDB-26.10.5" }},
		{"certificate", "certificate", func(f *fake, _ *Collector) {
			f.ndb.Certificates = []sources.CertificateRow{{Name: "a", Expires: f.at.Add(9 * 24 * time.Hour).Format("02-Jan-2006")}, {Name: "b", Expires: f.at.Add(90 * 24 * time.Hour).Format("02-Jan-2006")}}
		}},
		{"a table that cannot be read", "ndbinfo", func(f *fake, _ *Collector) { f.ndb.Missing["counters"] = "refused" }},
		{"MySQL server", "mysql", func(f *fake, _ *Collector) { f.mysql[0].Error = "refused" }},
		{"REST server not healthy", "rest", func(f *fake, c *Collector) {
			c.cfg.REST = config.Tier{Addresses: []string{"r:1"}, Expected: 1}
			f.rest = []sources.RESTServer{{Server: sources.Server{Name: "r"}}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, c := newFake()
			tc.set(f, c)
			if got := rules(f.step(c)); got != tc.want {
				t.Errorf("rules %q, want %q", got, tc.want)
			}
		})
	}
}

func TestReconnectedLink(t *testing.T) {
	f, c := newFake()
	link := sources.LinkRow{NodeID: 1, RemoteID: 2, Status: "CONNECTED", ConnectCount: 1, BytesSent: 1e9}
	f.ndb.Links = []sources.LinkRow{link}
	f.step(c)
	link.ConnectCount, link.BytesSent = 2, 2e9
	f.ndb.Links = []sources.LinkRow{link}
	s := f.step(c)
	if r := float64(s.Topology.Links[0].SendRate); !math.IsNaN(r) {
		t.Errorf("rate %v over a reconnect", r)
	}
	f.step(c)
	if s = f.step(c); rules(s) != "link" {
		t.Errorf("rules %q", rules(s))
	}
	f.at = f.at.Add(reconnectWindow)
	for range 4 {
		s = f.step(c)
	}
	if rules(s) != "" {
		t.Errorf("rules %q long after the reconnect", rules(s))
	}
}

func TestServersAreGroupedFromNodeIDs(t *testing.T) {
	f, c := newFake()
	for id := 67; id <= 70; id++ {
		f.ndb.Processes = append(f.ndb.Processes, sources.Process{NodeID: id, Type: "API", Name: "mysqld", URI: "mysql://10.0.1.1:3306/?server-id=1"})
	}
	f.ndb.Processes = append(f.ndb.Processes,
		sources.Process{NodeID: 80, Type: "API", Name: "epipe", URI: "ndb://10.0.7.7"},
		sources.Process{NodeID: 81, Type: "API", Name: "epipe", URI: "ndb://10.0.7.7"},
		// Claims the address of a MySQL server but is none.
		sources.Process{NodeID: 90, Type: "API", Name: "stranger", URI: "mysql://10.0.1.1:3306/"})
	top := f.step(c).Topology
	if ids := top.MySQL.Servers[0].NodeIDs; len(ids) != 4 {
		t.Errorf("MySQL server has node ids %v", ids)
	}
	if len(top.Others) != 2 || len(top.Others[0].NodeIDs) != 2 || top.Others[1].Process != "stranger" {
		t.Errorf("others %+v", top.Others)
	}
}

func TestSlowSamplesAreRarer(t *testing.T) {
	p := pace{base: 10 * time.Second, current: 10 * time.Second}
	if got := p.next(3 * time.Second); got != 20*time.Second {
		t.Errorf("after a slow sample %v", got)
	}
	for range 20 {
		p.next(time.Minute)
	}
	if p.current != maxInterval {
		t.Errorf("the longest interval is %v", p.current)
	}
	for range fastToRecover - 1 {
		p.next(time.Millisecond)
	}
	if p.current != maxInterval {
		t.Error("recovered too early")
	}
	if p.next(time.Millisecond) != p.base {
		t.Error("did not recover")
	}
}

func TestLostServersDoNotSlowDownSampling(t *testing.T) {
	f, c := newFake()
	f.slow = 3 * time.Second
	if f.step(c); c.pace.current != 2*Interval {
		t.Errorf("a slow answer: every %v", c.pace.current)
	}
	f, c = newFake()
	f.ndbErr, f.mysql[0].Error = errors.New("no answer in time"), "no answer in time"
	c.now = func() time.Time { f.at = f.at.Add(3 * time.Second); return f.at }
	if f.step(c); c.pace.current != Interval {
		t.Errorf("no MySQL server: every %v", c.pace.current)
	}
	f.mysql[0].Error = ""
	if f.step(c); c.pace.current != 2*Interval {
		t.Errorf("ndbinfo does not answer: every %v", c.pace.current)
	}
}

func TestValuesHoldBetweenRareReadings(t *testing.T) {
	f, c := newFake()
	f.step(c)
	f.ndb.Counters[0].Value += 100
	f.step(c)
	c.nextNDB = f.at.Add(time.Hour)
	f.step(c)
	if got := f.reads(c); got != 10 {
		t.Errorf("%v between two readings, want 10", got)
	}
}

func TestLatency(t *testing.T) {
	f, c := newFake()
	c.cfg.REST = config.Tier{Addresses: []string{"r:1"}, Expected: 2}
	server := func(name string, bounds, counts []float64) sources.RESTServer {
		return sources.RESTServer{Server: sources.Server{Name: name}, Healthy: true, Metrics: &sources.RESTMetrics{
			Latency: map[string]*sources.Histogram{"batch": {Bounds: bounds, Counts: counts}}}}
	}
	b := []float64{1, 2, math.Inf(1)}
	// A server that has run for long must not weigh more: only increases count.
	f.rest = []sources.RESTServer{server("a", b, []float64{1e6, 1e6, 1e6}), server("b", b, []float64{0, 0, 0})}
	f.step(c)
	f.rest = []sources.RESTServer{server("a", b, []float64{1e6, 1e6 + 10, 1e6 + 10}), server("b", b, []float64{10, 10, 10})}
	f.step(c)
	l := c.Latency(time.Minute)["batch"]
	if l.Requests != 20 || l.P50 != 1000 || l.P95 != 1900 {
		t.Errorf("%+v", l)
	}
	f.rest = []sources.RESTServer{server("a", b, []float64{5, 5, 5}), server("b", b, []float64{10, 10, 10})}
	f.step(c)
	if l := c.Latency(time.Minute)["batch"]; l.Requests != 20 {
		t.Errorf("a restarted server changed the requests to %v", l.Requests)
	}
}

func TestFragmentLoad(t *testing.T) {
	f, c := newFake()
	row := func(node, table, fragment int, name, parent string) sources.FragmentRow {
		return sources.FragmentRow{NodeID: node, TableID: table, Fragment: fragment, Name: name, Parent: parent}
	}
	f.frags = []sources.FragmentRow{row(1, 5, 0, "d/def/t", ""), row(1, 6, 0, "sys/def/5/PRIMARY", "d/def/t"), row(1, 5, 1, "d/def/t", ""), row(2, 5, 0, "d/def/t", "")}
	f.step(c)
	c.SampleFragments(context.Background())
	f.at = f.at.Add(10 * time.Second)
	f.frags[0].Reads, f.frags[1].Scans, f.frags[2].Reads, f.frags[3].Inserts = 100000, 10000, 10000, 1000
	c.SampleFragments(context.Background())
	h := c.Heat(time.Hour)
	last := h.Ticks[len(h.Ticks)-1]
	if l := last.Loads[FragmentKey{"d/def/t", 0, 1}]; l.Reads != 10000 || l.Scans != 1000 {
		t.Errorf("table and index together: %+v", l)
	}
	if l := TableLoads(h)["d/def/t"]; l.Busiest != 0 || l.Skew < 1.8 {
		t.Errorf("%+v", l)
	}

	f.ndb.Nodes[1].Status = "STARTING"
	f.step(c)
	f.frags[0].Scans, f.frags[3].Inserts = 1e9, 1e9
	c.SampleFragments(context.Background())
	h = c.Heat(time.Hour)
	last = h.Ticks[len(h.Ticks)-1]
	if len(last.Loads) != 0 || len(last.Paused) != 2 {
		t.Errorf("the copy of fragments to node 2 counts as load: %+v", last)
	}
	if l := TableLoads(h)["d/def/t"]; l.Reads != 11000 {
		t.Errorf("a pause lowers the mean to %v", l.Reads)
	}

	f.ndb.Nodes[1].Status = "STARTED"
	f.step(c)
	f.frags[0].Scans += 1e9
	c.SampleFragments(context.Background())
	if h = c.Heat(time.Hour); len(h.Ticks[len(h.Ticks)-1].Loads) != 0 {
		t.Error("the end of the copy counts as load")
	}
	f.step(c)
	f.frags[0].Reads += 1000
	c.SampleFragments(context.Background())
	if h = c.Heat(time.Hour); h.Ticks[len(h.Ticks)-1].Loads[FragmentKey{"d/def/t", 0, 1}].Reads != 100 {
		t.Errorf("after the recovery: %+v", h.Ticks[len(h.Ticks)-1])
	}
}

func TestIdleFragmentsCountForTheSkew(t *testing.T) {
	f, c := newFake()
	for i := range 8 {
		f.frags = append(f.frags, sources.FragmentRow{NodeID: 1, TableID: 5, Fragment: i, Name: "d/def/t"})
	}
	f.step(c)
	c.SampleFragments(context.Background())
	f.step(c)
	f.frags[3].Reads = 80000
	c.SampleFragments(context.Background())
	if l := TableLoads(c.Heat(time.Hour))["d/def/t"]; l.Skew != 8 || l.Busiest != 3 {
		t.Errorf("%+v", l)
	}
	for i, want := range []string{"", "", ""} {
		if s := f.step(c); rules(s) != want {
			t.Errorf("health check %d on one reading of the load: %q", i, rules(s))
		}
	}
}

func TestLoadOfManyTablesIsLimited(t *testing.T) {
	f, c := newFake()
	for i := range 4 * busiest {
		f.frags = append(f.frags, sources.FragmentRow{NodeID: 1, TableID: i, Name: "d/def/" + itoa(i)})
	}
	f.step(c)
	c.SampleFragments(context.Background())
	f.step(c)
	for i := range f.frags {
		f.frags[i].Reads = 10
	}
	c.SampleFragments(context.Background())
	tick := c.Heat(time.Hour).Ticks[0]
	if rest := tick.Loads[FragmentKey{"", -1, -1}]; len(tick.Loads) != busiest+1 || rest.Reads < 2999 || rest.Reads > 3001 {
		t.Errorf("%d entries, the rest is %+v", len(tick.Loads), rest)
	}
}

func TestLaterAnswerOfTheManagementServerWins(t *testing.T) {
	f, c := newFake()
	c.cfg.Management = config.Tier{Addresses: []string{"m:1186"}, Expected: 1}
	node := func(id int, status string) mgm.Node { return mgm.Node{ID: id, Type: "NDB", Status: status} }
	f.mgmt = []sources.ManagementServer{{Server: sources.Server{Name: "mgm-0"}, Nodes: []mgm.Node{node(1, "STARTED"), node(2, "STARTED"), node(3, "NO_CONTACT")}}}
	if s := f.step(c); s.Verdict != Healthy {
		t.Fatal(s.Verdict, rules(s))
	}
	c.nextNDB = f.at.Add(time.Hour)
	c.state.NDB.Interval = time.Hour
	f.mgmt[0].Nodes[1].Status = "NO_CONTACT"
	f.step(c)
	f.step(c)
	if s := f.step(c); rules(s) != "node-group" {
		t.Errorf("%s: %q", s.Verdict, rules(s))
	}
}

func TestStartingManagementServer(t *testing.T) {
	f, c := newFake()
	c.cfg.Management = config.Tier{Addresses: []string{"m:1186"}, Expected: 1}
	f.mgmt = []sources.ManagementServer{{Server: sources.Server{Name: "mgm-0"}, Starting: true}}
	if s := f.step(c); len(s.Findings) != 1 || s.Findings[0].Severity != Warning || !strings.Contains(s.Findings[0].Title, "starting") {
		t.Errorf("%+v", s.Findings)
	}
}

func TestAlertStaysWhileItsTableCannotBeRead(t *testing.T) {
	f, c := newFake()
	f.ndb.Memory = []sources.MemoryRow{{NodeID: 1, Type: "Data memory", Used: 97, Total: 100}}
	f.step(c)
	memory := f.ndb.Memory
	f.ndb.Memory, f.ndb.Missing["memoryusage"] = nil, "refused"
	for range 5 {
		if s := f.step(c); !strings.Contains(rules(s), "data-memory") {
			t.Fatal(rules(s))
		}
	}
	delete(f.ndb.Missing, "memoryusage")
	memory[0].Used = 10
	f.ndb.Memory = memory
	f.step(c)
	f.step(c)
	if s := f.step(c); rules(s) != "" {
		t.Error(rules(s))
	}
}

func TestPartOfTheCountersIsAGap(t *testing.T) {
	f, c := newFake()
	f.step(c)
	f.ndb.Counters[0].Value += 100
	f.ndb.Counters = f.ndb.Counters[:1]
	f.step(c)
	if got := f.reads(c); !math.IsNaN(got) {
		t.Errorf("%v reads per second without the counters of node 2", got)
	}
}

func TestRequestRates(t *testing.T) {
	f, c := newFake()
	c.cfg.REST = config.Tier{Addresses: []string{"r:1"}, Expected: 1}
	set := func(codes map[string]float64, rondis float64) {
		f.rest = []sources.RESTServer{{Server: sources.Server{Name: "r", Address: "10.0.2.1:4406"}, Healthy: true, Metrics: &sources.RESTMetrics{
			Responses: map[string]map[string]float64{"batch": codes, sources.Rondis: {"200": rondis}}}}}
	}
	last := func(k string) float64 {
		v := c.Window(time.Hour, func(k string) string { return k }).Values[k]
		if len(v) == 0 {
			return nan
		}
		return float64(v[len(v)-1])
	}
	set(map[string]float64{"200": 100}, 5000)
	f.step(c)
	set(map[string]float64{"200": 200, "500": 10}, 9000)
	f.step(c)
	if last("rest.requests") != 11 || last("rest.errors") != 1 || last("endpoint.Rondis.requests") != 400 {
		t.Errorf("%v requests, %v errors, %v commands", last("rest.requests"), last("rest.errors"), last("endpoint.Rondis.requests"))
	}
	f.rest[0].Metrics = nil
	f.step(c)
	if v := last("rest.requests"); !math.IsNaN(v) {
		t.Errorf("%v requests from a server without metrics", v)
	}

	f.mysql[0].Uptime, f.mysql[0].Questions = 1000*time.Second, 100
	f.step(c)
	f.mysql[0].Uptime, f.mysql[0].Questions = 5*time.Second, 500
	f.step(c)
	if v := last("mysql.m-0.questions"); !math.IsNaN(v) {
		t.Errorf("%v questions over a restart", v)
	}
}

func TestLatencyAfterSilence(t *testing.T) {
	f, c := newFake()
	c.cfg.REST = config.Tier{Addresses: []string{"r:1"}, Expected: 1}
	set := func(n float64) {
		f.rest = []sources.RESTServer{{Server: sources.Server{Name: "r"}, Healthy: true, Metrics: &sources.RESTMetrics{
			Latency: map[string]*sources.Histogram{"batch": {Bounds: []float64{1, math.Inf(1)}, Counts: []float64{n, n}}}}}}
	}
	set(0)
	f.step(c)
	f.rest[0].Metrics = nil
	for range 10 {
		f.step(c)
	}
	set(60000)
	f.step(c)
	if n := c.Latency(30 * time.Second)["batch"].Requests; n != 0 {
		t.Errorf("%v requests of an unknown time", n)
	}
}

func TestServersOnOneHost(t *testing.T) {
	f, c := newFake()
	f.mysql = []sources.MySQLServer{{Server: sources.Server{Name: "a", Address: "10.0.1.1:3306"}}, {Server: sources.Server{Name: "b", Address: "10.0.1.1:3307"}}}
	f.ndb.Processes = append(f.ndb.Processes,
		sources.Process{NodeID: 67, Type: "API", Name: "mysqld", URI: "mysql://10.0.1.1:3306/"},
		sources.Process{NodeID: 68, Type: "API", Name: "mysqld", URI: "mysql://10.0.1.1:3307/"})
	s := f.step(c).Topology.MySQL.Servers
	if len(s[0].NodeIDs) != 1 || len(s[1].NodeIDs) != 1 || s[1].NodeIDs[0] != 68 {
		t.Errorf("%v %v", s[0].NodeIDs, s[1].NodeIDs)
	}
}

func TestHistoryIsLimited(t *testing.T) {
	h := NewHistory()
	at := time.Unix(1_800_000_000, 0)
	for i := range historyTicks + 10 {
		h.Append(at.Add(time.Duration(i)*Interval), map[string]float64{"a": float64(i)})
	}
	end := at.Add((historyTicks + 9) * Interval)
	w := h.Window(2*time.Hour, end, func(k string) string { return k })
	if len(w.Times) != historyTicks || w.Values["a"][0] != 10 {
		t.Errorf("%d samples from %v", len(w.Times), w.Values["a"][0])
	}
	if w = h.Window(time.Minute, end, func(k string) string { return k }); len(w.Times) != 7 {
		t.Errorf("%d samples in a minute", len(w.Times))
	}
	many := map[string]float64{}
	for i := range MaxSeries + 50 {
		many[itoa(i)] = 1
	}
	if h.Append(end, many); len(h.series) > MaxSeries {
		t.Errorf("%d series", len(h.series))
	}
}

func TestFullQuotas(t *testing.T) {
	_, c := newFake()
	t0 := c.now()
	c.quotas.At = t0
	c.quotas.Data = &sources.QuotaSample{
		Databases: []mgm.Quota{{Name: "a", Limits: mgm.Limits{MemoryMB: 10}}, {Name: "b", Limits: mgm.Limits{MemoryMB: 10, DiskGB: 1}}, {Name: "c", Limits: mgm.Limits{RatePerSec: 1}}},
		Usage: []sources.DatabaseUsage{{Database: "a", Memory: 9.5 * (1 << 20)}, {Database: "b", Memory: 1 << 20, Disk: 1.2 * (1 << 30)},
			{Database: "c", Memory: 1 << 40}, {Database: "d", Memory: 1 << 40}}}
	f, at := c.fullQuotas()
	if len(f) != 2 || f[0].Subject != "b disk" || f[0].Value != "120% used" || f[1].Subject != "a memory" || f[1].Severity != Info || at != t0 {
		t.Errorf("%+v", f)
	}
	for i := range 20 {
		n := fmt.Sprint("x", i)
		c.quotas.Data.Databases = append(c.quotas.Data.Databases, mgm.Quota{Name: n, Limits: mgm.Limits{MemoryMB: 1}})
		c.quotas.Data.Usage = append(c.quotas.Data.Usage, sources.DatabaseUsage{Database: n, Memory: 1 << 20})
	}
	if f, _ := c.fullQuotas(); len(f) != quotasShown+1 || f[quotasShown].Title != "12 more databases have used up their quota, or almost" {
		t.Errorf("%d findings, %+v", len(f), f[len(f)-1])
	}
}
