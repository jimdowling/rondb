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

// Package demo is a cluster that does not exist. It answers like a real one,
// so that the UI can be shown, tested and developed without RonDB.
package demo

import (
	"context"
	"fmt"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/config"
	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/mgm"
	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/sources"
)

// Scenarios of the demo cluster.
var Scenarios = []string{"healthy", "degraded", "down", "nosql"}

const (
	User     = "demo"
	Password = "demo"

	groups, replicas, slots = 2, 2, 3
	partitions              = 8
	version                 = "26.10.4"
	gib                     = 1 << 30
)

type Cluster struct {
	scenario string
	start    time.Time
	at       atomic.Pointer[time.Time] // nil: the time is now

	mu     sync.Mutex
	quotas map[mgm.Kind][]mgm.Quota
	job    time.Time // start of the backup that was started in the UI
}

func New(scenario string) (*Cluster, error) {
	for _, s := range Scenarios {
		if s == scenario {
			return &Cluster{scenario: scenario, start: time.Now().Add(-9 * 24 * time.Hour), quotas: demoQuotas()}, nil
		}
	}
	return nil, fmt.Errorf("unknown demo %q, use one of %s", scenario, strings.Join(Scenarios, ", "))
}

func Config(listen string) *config.Config {
	return &config.Config{ClusterName: "demo", Listen: listen, AllowPlainHTTP: true, AllowedUsers: []string{User}, AdminUsers: []string{User}, Backups: config.Backups{Socket: "demo"},
		DataNodes:  config.DataNodes{NodeGroups: groups, ActiveReplicas: replicas},
		Management: config.Tier{Addresses: []string{"mgmds:1186"}, Expected: 2},
		MySQL:      config.MySQL{Tier: config.Tier{Addresses: []string{"mysqlds:3306"}, Expected: 3}, User: "dashboard"},
		REST:       config.Tier{Addresses: []string{"rdrs:4406"}, Expected: 2},
		LakeSync:   lakeSync}
}

// SetClock makes the cluster answer for t, or for now when t is zero.
func (c *Cluster) SetClock(t time.Time) {
	if t.IsZero() {
		c.at.Store(nil)
	} else {
		c.at.Store(&t)
	}
}

func (c *Cluster) now() time.Time {
	if t := c.at.Load(); t != nil {
		return *t
	}
	return time.Now()
}

// broken is when the problem of the scenario began.
func (c *Cluster) broken() bool {
	return c.scenario != "healthy" && c.now().After(c.start.Add(9*24*time.Hour-20*time.Minute))
}

func (c *Cluster) nodeUp(id int) bool {
	if !c.broken() {
		return true
	}
	switch c.scenario {
	case "degraded":
		return id != 5
	case "down":
		return id <= slots
	}
	return true
}

func dataNodes() []int {
	var ids []int
	for g := range groups {
		for r := range replicas {
			ids = append(ids, g*slots+r+1)
		}
	}
	return ids
}

// total is a counter that grows by about perSecond, with waves of different
// length. seed shifts them.
func (c *Cluster) total(perSecond, seed float64) float64 { return c.totalAt(c.now(), perSecond, seed) }

func (c *Cluster) totalAt(at time.Time, perSecond, seed float64) float64 {
	t := at.Sub(c.start).Seconds()
	v := t
	for i, w := range []float64{1800, 420, 97} {
		a := []float64{.35, .15, .1}[i]
		k := 2 * math.Pi / w
		v -= a * math.Cos(k*t+seed*float64(i+1)) / k
	}
	return math.Floor(perSecond * (v + 1000))
}

// level is a value around mid that moves by up to swing.
func (c *Cluster) level(mid, swing, seed float64) float64 {
	t := c.now().Sub(c.start).Seconds()
	return mid + swing*(.6*math.Sin(t/280+seed)+.4*math.Sin(t/37+3*seed))
}

func nodeIP(id int) string { return fmt.Sprintf("10.0.1.%d", id) }

func (c *Cluster) Management(context.Context) []sources.ManagementServer {
	var nodes []mgm.Node
	for id := 1; id <= groups*slots; id++ {
		n := mgm.Node{ID: id, Type: "NDB", Status: "NO_CONTACT"}
		if (id-1)%slots < replicas && c.nodeUp(id) {
			n.Status, n.Version, n.Address, n.NodeGroup = "STARTED", version, nodeIP(id), (id-1)/slots
		}
		nodes = append(nodes, n)
	}
	var out []sources.ManagementServer
	for i := range 2 {
		out = append(out, sources.ManagementServer{Nodes: nodes,
			Server: sources.Server{Name: fmt.Sprintf("mgmds-%d", i), Address: fmt.Sprintf("10.0.2.%d:1186", i+1)}})
	}
	return out
}

func (c *Cluster) mysqlUp(i int) bool {
	return !c.broken() || c.scenario != "nosql" && !(c.scenario == "degraded" && i == 2)
}

func (c *Cluster) MySQL(context.Context) []sources.MySQLServer {
	var out []sources.MySQLServer
	for i := range 3 {
		s := sources.MySQLServer{Server: mysqlServer(i), Version: version + "-cluster",
			Uptime: c.now().Sub(c.start), ThreadsConnected: int64(c.level(40, 12, float64(i))),
			ThreadsRunning: int64(c.level(5, 3, float64(i))), Questions: c.total(900+200*float64(i), float64(i))}
		if !c.mysqlUp(i) {
			s = sources.MySQLServer{Server: mysqlServer(i)}
			s.Error = "connection refused"
		}
		out = append(out, s)
	}
	return out
}

func mysqlServer(i int) sources.Server {
	return sources.Server{Name: fmt.Sprintf("mysqlds-%d", i), Address: fmt.Sprintf("10.0.3.%d:3306", i+1)}
}

func (c *Cluster) noSQL() error {
	if c.broken() && c.scenario == "nosql" {
		return fmt.Errorf("no MySQL server answers: mysqlds-0: connection refused; mysqlds-1: connection refused; mysqlds-2: connection refused")
	}
	return nil
}

func (c *Cluster) NDB(context.Context) (*sources.NDBSample, error) {
	if err := c.noSQL(); err != nil {
		return nil, err
	}
	now := c.now()
	s := &sources.NDBSample{Time: now, Via: "mysqlds-0", Missing: map[string]string{}}
	for id := 1; id <= groups*slots; id++ {
		s.ConfigNodes = append(s.ConfigNodes, sources.ConfigNode{NodeID: id, Type: "NDB",
			Hostname: fmt.Sprintf("node-group-%d-%d.ndbmtd.demo", (id-1)/slots, (id-1)%slots)})
	}
	for i := range 2 {
		id := 65 + i
		s.ConfigNodes = append(s.ConfigNodes, sources.ConfigNode{NodeID: id, Type: "MGM", Hostname: fmt.Sprintf("mgmds-%d.mgmds.demo", i)})
		s.Processes = append(s.Processes, process(id, "MGM", "ndb_mgmd", fmt.Sprintf("ndb://10.0.2.%d:1186", i+1)))
	}
	for i := range 3 {
		if c.mysqlUp(i) {
			for k := range 4 {
				s.Processes = append(s.Processes, process(67+4*i+k, "API", "mysqld", fmt.Sprintf("mysql://10.0.3.%d:3306/", i+1)))
			}
		}
	}
	for i := range 2 {
		for k := range 2 {
			s.Processes = append(s.Processes, process(195+2*i+k, "API", "rdrs2", fmt.Sprintf("ndb://10.0.4.%d", i+1)))
		}
	}
	s.Processes = append(s.Processes, process(210, "API", "onlinefs", "ndb://10.0.5.7"))
	ids := dataNodes()
	for n, id := range ids {
		if !c.nodeUp(id) {
			continue
		}
		x := float64(n)
		s.Nodes = append(s.Nodes, sources.NodeRow{NodeID: id, Uptime: int64(now.Sub(c.start).Seconds()), Status: "STARTED"})
		s.Processes = append(s.Processes, process(id, "NDB", "ndbmtd", "ndb://"+nodeIP(id)))
		s.Membership = append(s.Membership, sources.Membership{NodeID: id, Group: (id - 1) / slots, Arbitrator: 65,
			ArbState: "ARBIT_RUN", ArbConnected: true, PresidentNode: 1})
		c.memory(s, id, x)
		for part := range 4 {
			s.LogSpaces = append(s.LogSpaces, sources.LogSpaceRow{NodeID: id, Type: "REDO", Part: part, Total: 4 * gib,
				Used: 4 * gib * c.level(.22+.04*float64(part), .1, x+float64(part))})
		}
		s.LogSpaces = append(s.LogSpaces, sources.LogSpaceRow{NodeID: id, Type: "DD-UNDO", Total: 4 * gib, Used: 4 * gib * c.level(.08, .03, x)})
		for name, rate := range map[string]float64{"READS": 21000, "WRITES": 5200, "COMMITS": 9800, "ABORTS": 60, "TABLE_SCANS": 2, "RANGE_SCANS": 340} {
			s.Counters = append(s.Counters, sources.CounterRow{NodeID: id, Name: name, Value: c.total(rate, x+float64(len(name)))})
		}
		for thr := range 8 {
			name, base := "recv_ldm_tc", 46.0
			switch thr {
			case 0:
				name = "recv_ldm_tc_main"
			case 1:
				name = "recv_ldm_tc_rep"
			case 7:
				name, base = "send", 21
			}
			if thr == 3 {
				base = 71
			}
			use := c.level(base, 14, x+float64(thr)*1.7)
			s.CPU = append(s.CPU, sources.CPURow{NodeID: id, Thread: thr, Name: name, User: int(use * .72), System: int(use * .28),
				Exec: int(use), Sending: int(use / 9)})
		}
		s.DiskPages = append(s.DiskPages, sources.DiskPageRow{NodeID: id, Read: c.total(80, x), Written: c.total(45, x),
			DirectHits: c.total(6100, x), WaitQueue: c.total(9, x), WaitIO: c.total(74, x)})
		for _, to := range append([]int{65, 66}, ids...) {
			if to == id {
				continue
			}
			l := sources.LinkRow{NodeID: id, RemoteID: to, Status: "CONNECTED", ConnectCount: 1, Encrypted: true,
				BytesSent: c.total(9e6/(1+float64(to%5)), x+float64(to)), BytesReceived: c.total(8e6, x)}
			if to >= 65 {
				l.BytesSent = c.total(2200, x)
			} else if !c.nodeUp(to) {
				l.Status = "CONNECTING"
			}
			s.Links = append(s.Links, l)
		}
		s.Certificates = append(s.Certificates, sources.CertificateRow{NodeID: id, Name: fmt.Sprintf("RonDB data node %d", id),
			Expires: now.Add(80 * 24 * time.Hour).Format("02-Jan-2006")})
	}
	s.Checkpoints = []sources.CheckpointRow{{Status: "COMPLETED", Tables: 58}, {Status: "ACTIVE", Tables: 3}}
	return s, nil
}

func process(id int, kind, name, uri string) sources.Process {
	return sources.Process{NodeID: id, Type: kind, Version: "RonDB-" + version, Name: name, URI: uri}
}

func (c *Cluster) memory(s *sources.NDBSample, id int, x float64) {
	used := c.level(.61, .015, x)
	if c.broken() && id > slots {
		used = c.level(.885, .004, x)
	}
	s.Memory = append(s.Memory,
		sources.MemoryRow{NodeID: id, Type: "Data memory", Used: 48 * gib * used, Total: 48 * gib},
		sources.MemoryRow{NodeID: id, Type: "Long message buffer", Used: 6 << 20, Total: 92 << 20})
	pages := func(g float64) float64 { return math.Floor(g * gib / sources.PageSize) }
	for _, r := range []struct {
		name             string
		used, reserv, mx float64
	}{
		{"TOTAL_GLOBAL_MEMORY", 48*used + 9.2, 64, 64}, {"DATA_MEMORY", 48 * used, 48, 48},
		{"DISK_PAGE_BUFFER", 4, 4, 4}, {"TRANSACTION_MEMORY", c.level(1.6, .5, x), 1, 0},
		{"SCHEMA_MEMORY", .9, .5, 2}, {"REPLICATION_MEMORY", c.level(.3, .1, x), .2, 2},
		{"TRANSPORTER_BUFFERS", c.level(.35, .2, x), .5, 1.5}, {"JOBBUFFER", .2, .3, .8},
		{"QUERY_MEMORY", c.level(.4, .3, x), 0, 0},
	} {
		row := sources.ResourceRow{NodeID: id, Name: r.name, Used: pages(r.used), Reserved: pages(r.reserv), Max: pages(r.mx)}
		if r.mx == 0 {
			row.Max = sources.NoLimit
		}
		s.Resources = append(s.Resources, row)
	}
}

func (c *Cluster) REST(context.Context) []sources.RESTServer {
	var out []sources.RESTServer
	for i := range 2 {
		x := float64(i)
		m := &sources.RESTMetrics{Responses: map[string]map[string]float64{}, Latency: map[string]*sources.Histogram{},
			Connections: math.Floor(c.level(64, 20, x)), NDBConnected: true, NDBObjects: 32, MemoryLimit: 2 * gib,
			Buffers: map[string]map[string]float64{
				"request":  {"allocated": 160, "free": 131, "in_use": math.Floor(c.level(29, 12, x)), "peak": 74},
				"response": {"allocated": 160, "free": 122, "in_use": math.Floor(c.level(38, 14, x)), "peak": 91}},
			BufferEvents: map[string]map[string]float64{
				"request": {"allocated": 160, "rejected": 0, "retry": 0}, "response": {"allocated": 160, "rejected": 0, "retry": 2}}}
		for _, e := range []struct {
			name         string
			rate, median float64 // ms
			bounds       []float64
		}{
			{"pk-read", 2600, .55, []float64{.1, .2, .4, .8, 1.6, 3.2, 6.4, 12.8}},
			{"batch", 1450, 1.4, []float64{.25, .5, 1, 2, 4, 8, 16, 32}},
			{"feature_store", 820, 1.9, []float64{.25, .5, 1, 2, 4, 8, 16, 32}},
			{"batch_feature_store", 210, 4.6, []float64{1, 2, 4, 8, 16, 32, 64}},
			{"scan", 36, 11, []float64{1, 5, 10, 20, 50, 100, 500}},
			{"ronsql", 4, 48, []float64{5, 10, 50, 100, 500, 1000}},
			{"feature_store_scan", 0, 8, []float64{1, 5, 10, 20, 50, 100, 500}},
		} {
			n := c.total(e.rate, x+e.median)
			m.Responses[e.name] = map[string]float64{"200": n, "400": c.total(e.rate/900, x), "500": c.total(e.rate/9000, x), "other": 0}
			h := &sources.Histogram{Sum: n * e.median / 800}
			for _, b := range e.bounds {
				// A log-normal distribution around the median.
				share := .5 * (1 + math.Erf(math.Log(b/e.median)/.75))
				h.Bounds, h.Counts = append(h.Bounds, b/1000), append(h.Counts, math.Floor(n*share))
			}
			h.Bounds, h.Counts = append(h.Bounds, math.Inf(1)), append(h.Counts, n)
			m.Latency[e.name] = h
		}
		out = append(out, sources.RESTServer{Server: restServer(i), Healthy: !(c.broken() && c.scenario == "down"), Metrics: m})
	}
	return out
}

func restServer(i int) sources.Server {
	return sources.Server{Name: fmt.Sprintf("rdrs-%d", i), Address: fmt.Sprintf("10.0.4.%d:4406", i+1)}
}

func (c *Cluster) Statements(context.Context) []sources.ServerStatements {
	var out []sources.ServerStatements
	now := c.now()
	for i := range 3 {
		s := sources.ServerStatements{Server: mysqlServer(i), Enabled: true, Since: c.start}
		if !c.mysqlUp(i) {
			s.Error = "connection refused"
			out = append(out, s)
			continue
		}
		for n, q := range []struct {
			schema, text                         string
			rate, avg, max, examined, sent, errs float64
		}{
			{"shop", "SELECT * FROM `orders` WHERE `customer_id` = ? ORDER BY `created` DESC LIMIT ?", 310, 2.1, 640, 48, 20, 0},
			{"shop", "SELECT `status` , COUNT ( * ) , SUM ( `amount` ) FROM `orders` GROUP BY `status`", .4, 912, 4210, 1.9e6, 5, 0},
			{"shop", "INSERT INTO `order_lines` ( `order_id` , `line` , `sku` , `quantity` , `price` ) VALUES (...)", 420, .8, 210, 0, 0, .0004},
			{"features", "SELECT `f` . * FROM `transactions_1` `f` JOIN `merchants_2` `m` ON `f` . `merchant_id` = `m` . `id` WHERE `f` . `cc_num` = ?", 64, 6.4, 890, 130, 30, 0},
			{"shop", "UPDATE `stock` SET `available` = `available` - ? WHERE `sku` = ? AND `available` >= ?", 150, 1.3, 1510, 1, 0, .012},
			{"", "SELECT @@`version_comment` LIMIT ?", 1, .1, 3, 1, 1, 0},
			{"shop", "DELETE FROM `carts` WHERE `updated` < ?", .02, 380, 2900, 52000, 0, 0},
			{"audit", "SELECT * FROM `log` WHERE `message` LIKE ? LIMIT ?", .05, 2410, 9100, 3.1e6, 100, .02},
		} {
			count := c.total(q.rate, float64(n+i))
			s.Rows = append(s.Rows, sources.Statement{Schema: q.schema, Digest: fmt.Sprintf("%064x", n+1), Text: q.text, Count: count,
				TotalMs: count * q.avg, MaxMs: q.max, RowsExamined: count * q.examined, RowsSent: count * q.sent,
				Errors: math.Floor(count * q.errs), FirstSeen: c.start, LastSeen: now.Add(-time.Duration(n) * time.Second)})
		}
		out = append(out, s)
	}
	return out
}

func (c *Cluster) SlowScans(context.Context) []sources.ServerSlowScans {
	now := c.now()
	s := sources.ServerSlowScans{Server: restServer(0), Enabled: true, ThresholdUs: 10000, Total: 214}
	for i := range 12 {
		exec := 9000 + 5200*float64((i*7)%11)
		next := 3000 + 2100*float64((i*5)%7)
		s.Scans = append(s.Scans, sources.SlowScan{Time: now.Add(-time.Duration(i*i*21+4) * time.Second), TotalUs: exec + next + 1240,
			Timings:  map[string]float64{"execute": exec, "next_result": next, "json_serialize": 700, "json_parse": 60, "preparation": 310, "validation": 40, "callback": 130},
			Database: "features", Table: []string{"transactions_1", "merchants_2"}[i%2], Index: []string{"PRIMARY", ""}[i%2],
			Rows: float64(400 + 137*i), Limit: 5000, HasFilter: i%3 == 0})
	}
	return []sources.ServerSlowScans{s, {Server: restServer(1), ThresholdUs: 10000}}
}

type demoTable struct {
	id                     int
	db, name               string
	memory, disk, load     float64
	hot                    int // fragment with most of the load, -1 for none
	readBackup, replicated bool
}

var tables = []demoTable{
	{21, "shop", "orders", 14.2, 0, 5200, -1, true, false},
	{24, "shop", "order_lines", 9.8, 0, 4100, -1, true, false},
	{27, "shop", "stock", .6, 0, 2900, 5, true, false},
	{30, "features", "transactions_1", 21.5, 88, 6100, 2, true, false},
	{33, "features", "merchants_2", .4, 0, 1500, -1, true, true},
	{36, "shop", "carts", 1.1, 0, 640, -1, true, false},
	{45, "features", "profiles_1", .3, 0, 0, -1, true, false},
	{39, "audit", "log", 2.7, 41, 90, -1, false, false},
	{42, "mysql", "ndb_apply_status", .0001, 0, 0, -1, false, false},
}

func (c *Cluster) Tables(context.Context) (*sources.TablesSample, error) {
	if err := c.noSQL(); err != nil {
		return nil, err
	}
	s := &sources.TablesSample{Time: c.now(), Missing: map[string]string{}}
	for _, t := range tables {
		s.Usage = append(s.Usage, sources.TableUsage{Database: t.db, Table: t.name, Memory: t.memory * gib, FreeMemory: t.memory * gib * .06, DiskMemory: t.disk * gib})
		storage := "MEMORY"
		if t.disk > 0 {
			storage = "DISK"
		}
		s.Info = append(s.Info, sources.TableInfo{TableID: t.id, ReadBackup: t.readBackup, FullyReplicated: t.replicated, Storage: storage, Balance: "FOR_RP_BY_LDM"})
		s.Names = append(s.Names, sources.TableName{TableID: t.id, FQName: t.db + "/def/" + t.name})
		for f := range partitions {
			g := f % groups
			s.Fragments = append(s.Fragments, sources.TableFragment{TableID: t.id, Partition: f, Fragment: f, Primary: g*slots + 1 + (f/groups)%replicas, Alive: replicas})
		}
	}
	return s, nil
}

func (c *Cluster) FragmentLoad(context.Context) (*sources.FragmentSample, error) {
	if err := c.noSQL(); err != nil {
		return nil, err
	}
	s := &sources.FragmentSample{Time: c.now(), Took: 40 * time.Millisecond}
	for _, t := range tables {
		for f := range partitions {
			for r := range replicas {
				id := (f%groups)*slots + 1 + r
				if !c.nodeUp(id) {
					continue
				}
				load := t.load / partitions
				if f == t.hot {
					load *= 7
				}
				seed := float64(t.id + f)
				primary := (f/groups)%replicas == r
				row := sources.FragmentRow{NodeID: id, Instance: 1 + f/groups%4, TableID: t.id, Fragment: f, Type: "User table",
					Name:    t.db + "/def/" + t.name,
					Inserts: c.total(load*.12, seed), Updates: c.total(load*.1, seed), Deletes: c.total(load*.02, seed), Commits: c.total(load*.24, seed)}
				if primary {
					row.Reads, row.Scans = c.total(load*.8, seed), c.total(load*.03, seed)
				}
				s.Rows = append(s.Rows, row)
			}
		}
	}
	return s, nil
}

func (c *Cluster) Transactions(context.Context) (*sources.TransactionsSample, error) {
	if err := c.noSQL(); err != nil {
		return nil, err
	}
	s := &sources.TransactionsSample{Time: c.now(), Missing: map[string]string{}}
	for _, t := range tables {
		s.Names = append(s.Names, sources.TableName{TableID: t.id, FQName: t.db + "/def/" + t.name})
	}
	s.Transactions = []sources.Transaction{
		{NodeID: 1, Instance: 1, ID: "4300080001a2f", State: "Started", Operations: 3, InactiveSeconds: 12, ClientNodeID: 67},
		{NodeID: 2, Instance: 3, ID: "47000c0002b10", State: "Started", Operations: 1, Outstanding: 1, ClientNodeID: 71},
		{NodeID: 4, Instance: 2, ID: "c300100000c44", State: "Started", Operations: 4, Outstanding: 2, ClientNodeID: 195},
		{NodeID: 1, Instance: 2, ID: "44000400011c9", State: "Started", Operations: 1, Outstanding: 1, ClientNodeID: 68},
	}
	s.Locks = []sources.Lock{
		{NodeID: 1, Instance: 1, TableID: 27, Fragment: 5, RowID: "1a0042", TransID: "4300080001a2f", Mode: "X", State: "H", Operation: "UPDATE", DurationMs: 12210, LockNum: 101},
		{NodeID: 1, Instance: 1, TableID: 27, Fragment: 5, RowID: "1a0042", TransID: "47000c0002b10", Mode: "X", State: "W", Operation: "UPDATE", DurationMs: 860, LockNum: 102, WaitingFor: 101},
		{NodeID: 1, Instance: 1, TableID: 27, Fragment: 5, RowID: "1a0042", TransID: "44000400011c9", Mode: "S", State: "W", Operation: "READ", DurationMs: 310, LockNum: 103, WaitingFor: 102},
	}
	return s, nil
}

func (c *Cluster) Listen(ctx context.Context, connected func(string), event func(server, line string)) error {
	connected("mgmds-0")
	lines := []string{
		"Node 1: Local checkpoint 4182 started. Keep GCI = 9912408 oldest restorable GCI = 9912391",
		"Node 1: Local checkpoint 4182 completed",
		"Node 2: Communication to Node 210 opened",
		"Node 4: Node 210 Connected",
		"Node 1: Backup 73 started from node 65",
		"Node 1: Backup 73 started from node 65 completed. StartGCP: 9912440 StopGCP: 9912462",
	}
	if c.scenario == "degraded" {
		lines = append([]string{"Node 5: Node shutdown initiated", "Node 5: Node shutdown completed.", "Node 1: Node 5 Disconnected"}, lines...)
	}
	for i := 0; ; i++ {
		event("mgmds-0", lines[i%len(lines)])
		wait := 9 * time.Second
		if i < len(lines) {
			wait = 0
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}

func (c *Cluster) Login(_ context.Context, user, password string) error {
	if user != User || password != Password {
		return sources.ErrLoginRefused
	}
	return nil
}
