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
)

const (
	Healthy        = "healthy"
	Degraded       = "degraded"
	ClusterDown    = "down"
	VerdictUnknown = "unknown"

	// Info does not change the verdict.
	Info     = "info"
	Warning  = "warning"
	Critical = "critical"
)

// Finding is a health rule that is violated.
type Finding struct {
	Rule     string `json:"rule"`
	Subject  string `json:"subject"`
	Severity string `json:"severity"`
	Title    string `json:"title"`
	Value    string `json:"value"`
	Limit    string `json:"limit"`
	// Action is what to do about it.
	Action string    `json:"action"`
	Page   string    `json:"page"`
	Since  time.Time `json:"since"`
	// down: no data can be served because of it.
	down bool
}

const (
	memoryWarning, memoryCritical = 85, 95
	redoCritical                  = 75
	reconnectWindow               = 5 * time.Minute
	certificateWarning            = 14 * 24 * time.Hour
)

// coverage is how much of the cluster a state describes.
type coverage int

const (
	nothing coverage = iota
	partly           // enough for a problem, not for saying that there is none
	complete
)

// evaluate applies all rules to one state. A source that is not fresh fires
// no rule about the cluster: it lowers the coverage instead.
func evaluate(c *config.Config, s *State) (found []Finding, seen coverage) {
	add := func(f Finding) { found = append(found, f) }
	t := &s.Topology
	ndb := s.NDB.fresh()
	known, all := false, ndb != nil && ndb.Missing["nodes"] == ""
	for _, g := range t.NodeGroups {
		unknown := 0
		for _, n := range g.Nodes {
			if n.State != Unknown && n.State != Unused {
				known = true
			}
			if n.State == Unknown {
				unknown++
			}
		}
		all = all && len(g.Nodes) > 0 && unknown == 0
		if len(g.Nodes) == 0 || g.Started+unknown >= g.Expected {
			continue
		}
		f := Finding{Rule: "node-group", Subject: fmt.Sprintf("Node group %d", g.ID), Severity: Critical, Page: "topology",
			Title: fmt.Sprintf("Node group %d runs with fewer replicas than expected", g.ID),
			Value: fmt.Sprintf("%d started", g.Started), Limit: fmt.Sprintf("expected: %d", g.Expected),
			Action: "Start the missing data node. Until then the loss of another node of this group stops the cluster."}
		if g.Started > 1 {
			f.Action = "Start the missing data node."
		}
		if g.Started+unknown == 0 {
			f.Title, f.down = fmt.Sprintf("Node group %d has no started data node", g.ID), true
			f.Action = "The cluster cannot serve data. Look at the logs of its data nodes and start them."
		}
		add(f)
	}
	tierRule := func(t Tier, rule, name, page, none, some string) {
		if !t.Configured || t.Stale || len(t.Servers) == 0 && t.Ready == t.Expected {
			return
		}
		f := Finding{Rule: rule, Subject: name, Page: page, Value: fmt.Sprintf("%d ready", t.Ready),
			Limit: fmt.Sprintf("expected: %d", t.Expected)}
		starting := slices.ContainsFunc(t.Servers, func(s TierServer) bool { return s.State == Starting })
		switch {
		case t.Ready == 0 && starting:
			f.Severity, f.Title, f.Action = Warning, "The "+name+" is starting", "Wait until it is ready."
		case t.Ready == 0:
			f.Severity, f.Title, f.Action = Critical, "No "+name+" answers", none
		case t.Ready < t.Expected:
			f.Severity, f.Title, f.Action = Warning, "Fewer "+name+"s ready than expected", some
		default:
			return
		}
		add(f)
	}
	tierRule(t.Management, "management", "management server", "topology",
		"Running nodes go on without it, but none can start or restart. Start a management server.",
		"Start the missing management server.")
	tierRule(t.MySQL, "mysql", "MySQL server", "mysql",
		"SQL clients cannot connect, and most of this dashboard has no data. Look at the logs of the MySQL servers.",
		"Look at the logs of the missing MySQL server.")
	tierRule(t.REST, "rest", "REST server", "rest",
		"REST clients cannot read or write. Look at the logs of the REST servers.",
		"Look at the logs of the missing REST server.")

	n := len(found)
	tierRule(t.LakeSync, "lakesync", "lakeSync server", "sync",
		"Nothing is copied to the Iceberg tables. Look at the logs of the lakeSync servers.",
		"While one server is left the copies go on, but changes are lost to them if it stops too.")
	for i := range found[n:] {
		// The database works without it.
		found[n+i].Severity = Warning
	}

	if s.NDB.Error != "" && ndb == nil && t.MySQL.Ready > 0 {
		add(Finding{Rule: "ndbinfo", Subject: "ndbinfo", Severity: Warning, Page: "topology",
			Title: "The state of the data nodes cannot be read", Value: s.NDB.Error, Limit: "",
			Action: "Check the grants of the collector account of the dashboard."})
	}
	if ndb != nil && len(ndb.Missing) > 0 {
		add(Finding{Rule: "ndbinfo", Subject: "tables", Severity: Warning, Page: "nodes",
			Title:  "Some of the state of the data nodes cannot be read",
			Value:  strings.Join(slices.Sorted(maps.Keys(ndb.Missing)), ", "),
			Action: "Expected during a rolling upgrade. What is not read is not checked either."})
	}
	if ndb != nil {
		if t.ArbitratorKnown && !t.ArbitratorRunning && c.DataNodes.ActiveReplicas > 1 {
			add(Finding{Rule: "arbitrator", Subject: "Arbitrator", Severity: Critical, Page: "topology",
				Title: "The cluster has no arbitrator", Value: "none", Limit: "expected: 1",
				Action: "Start a management server. Without an arbitrator the data nodes can all stop when the network between them breaks."})
		}
		names := nodeNames(t)
		for _, m := range ndb.Memory {
			if m.Type != "Data memory" || m.Total <= 0 {
				continue
			}
			p := 100 * m.Used / m.Total
			if p <= memoryWarning {
				continue
			}
			f := Finding{Rule: "data-memory", Subject: names[m.NodeID], Severity: Warning, Page: "nodes",
				Title: "Data memory of " + names[m.NodeID] + " is almost full",
				Value: fmt.Sprintf("%.0f%% used", p), Limit: fmt.Sprintf("limit: %d%%", memoryWarning),
				Action: "Delete data, move columns to disk, or give the data nodes more memory. Writes fail when it is full."}
			if p > memoryCritical {
				f.Severity, f.Limit = Critical, fmt.Sprintf("limit: %d%%", memoryCritical)
			}
			add(f)
		}
		redo := map[int]float64{}
		for _, l := range ndb.LogSpaces {
			if l.Type == "REDO" && l.Total > 0 {
				redo[l.NodeID] = max(redo[l.NodeID], 100*l.Used/l.Total)
			}
		}
		for id, p := range redo {
			if p > redoCritical {
				add(Finding{Rule: "redo", Subject: names[id], Severity: Critical, Page: "nodes",
					Title: "The REDO log of " + names[id] + " is filling up",
					Value: fmt.Sprintf("%.0f%% of its fullest part", p), Limit: fmt.Sprintf("limit: %d%%", redoCritical),
					Action: "Checkpoints do not keep up with the writes. Write less, use a faster disk, or make the REDO log larger. Writes fail when a part is full."})
			}
		}
		add2 := func(l Link, title, value, action string) {
			add(Finding{Rule: "link", Subject: fmt.Sprintf("%s to %s", names[l.From], names[l.To]), Severity: Warning,
				Page: "topology", Title: title, Value: value, Action: action})
		}
		for _, l := range t.Links {
			at, again := s.Reconnected[linkKey{l.From, l.To}]
			switch {
			case names[l.To] == "": // a management server, which has its own rule
			case l.Overloaded:
				add2(l, "A link between data nodes is overloaded", "overloaded",
					"Look at the network, and at the CPU use of the send threads. SendBufferMemory may be too small.")
			case again && s.At.Sub(at) < reconnectWindow:
				add2(l, "A link between data nodes was interrupted", fmt.Sprintf("reconnected %d×", l.Reconnects),
					"Look at the network between the two nodes. This is expected after a restart of one of them.")
			}
		}
		for _, x := range ndb.Certificates {
			at, err := time.Parse("02-Jan-2006", x.Expires)
			if err != nil || at.Sub(s.At) > certificateWarning {
				continue
			}
			add(Finding{Rule: "certificate", Subject: x.Name, Severity: Warning, Page: "topology",
				Title: "A certificate of the cluster links expires soon", Value: "expires " + x.Expires, Limit: "limit: 14 days before",
				Action: "Create new node certificates and restart the nodes one by one."})
		}
	}
	if v := versions(t); len(v) > 1 {
		add(Finding{Rule: "versions", Subject: "Versions", Severity: Warning, Page: "topology",
			Title: "Servers run different versions of RonDB", Value: strings.Join(v, ", "), Limit: "expected: 1 version",
			Action: "Expected during a rolling upgrade. Otherwise upgrade the servers with the older version."})
	}
	switch {
	case !known:
		return found, nothing
	case !all:
		return found, partly
	}
	return found, complete
}

func nodeNames(t *Topology) map[int]string {
	m := map[int]string{}
	for _, g := range t.NodeGroups {
		for _, n := range g.Nodes {
			m[n.ID] = n.Name
		}
	}
	return m
}

func versions(t *Topology) []string {
	seen := map[string]bool{}
	for _, g := range t.NodeGroups {
		for _, n := range g.Nodes {
			if n.State == Up {
				seen[n.Version] = true
			}
		}
	}
	for _, tier := range []Tier{t.Management, t.MySQL, t.REST} {
		for _, s := range tier.Servers {
			if s.State == Up {
				seen[s.Version] = true
			}
		}
	}
	delete(seen, "")
	out := make([]string, 0, len(seen))
	for v := range seen {
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

// hold is the number of samples a rule has to be violated before it is
// shown, and to be fine again before it is cleared.
const hold = 3

type holder struct {
	rules   map[string]*held
	samples int
}

type held struct {
	finding   Finding
	bad, good int
	active    bool
}

func newHolder() *holder { return &holder{rules: map[string]*held{}} }

// evaluate counts a rule only in samples that read again what it looks at,
// which observed tells by the name of the rule.
func (h *holder) evaluate(now time.Time, found []Finding, seen coverage, observed func(rule string) bool) ([]Finding, string) {
	h.samples++
	violated := map[string]bool{}
	for _, f := range found {
		k := f.Rule + "\x00" + f.Subject
		violated[k] = true
		r := h.rules[k]
		if r == nil {
			r = &held{finding: f}
			r.finding.Since = now
			h.rules[k] = r
		}
		f.Since = r.finding.Since
		r.finding = f
		if observed(f.Rule) {
			r.bad++
			r.good = 0
		}
		// Right after the start there is nothing to compare with: a problem
		// that is there already is shown at once.
		r.active = r.active || r.bad >= hold || h.samples == 1
	}
	out := []Finding{}
	for k, r := range h.rules {
		// Without data a rule neither fires nor clears.
		if !violated[k] && observed(r.finding.Rule) {
			r.bad = 0
			if r.good++; r.good >= hold || !r.active {
				delete(h.rules, k)
				continue
			}
		}
		if r.active {
			out = append(out, r.finding)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Severity != b.Severity {
			return rank[a.Severity] < rank[b.Severity]
		}
		return a.Rule+a.Subject < b.Rule+b.Subject
	})
	verdict := Healthy
	for _, f := range out {
		if f.Severity != Info {
			verdict = Degraded
		}
	}
	if seen == nothing || seen == partly && verdict == Healthy {
		verdict = VerdictUnknown
	}
	for _, f := range out {
		if f.down && seen != nothing {
			verdict = ClusterDown
		}
	}
	return out, verdict
}

func (c *Collector) evaluateHeld(now time.Time, s *State) ([]Finding, string) {
	found, seen := evaluate(c.cfg, s)
	skewed, at := c.skewed()
	newLoad := at.After(c.skewAt)
	c.skewAt = at
	full, at := c.fullQuotas()
	newQuotas := at.After(c.quotaAt)
	c.quotaAt = at
	purge, at := c.ttlStopped()
	newTTL := at.After(c.ttlAt)
	c.ttlAt = at
	return c.holder.evaluate(now, slices.Concat(found, skewed, full, purge, syncFindings(s, c.LateAfter())), seen, func(rule string) bool {
		read := func(table string) bool { return s.NDB.At.Equal(s.At) && s.NDB.Data.Missing[table] == "" }
		switch rule {
		case "node-group":
			return seen != nothing && (read("nodes") || s.Topology.Management.Ready > 0)
		case "arbitrator":
			return read("membership")
		case "data-memory":
			return read("memoryusage")
		case "redo":
			return read("logspaces")
		case "link":
			return read("transporters")
		case "certificate":
			return read("certificates")
		case "ndbinfo":
			return s.NDB.tried
		case "skew":
			return newLoad
		case "quota":
			return newQuotas
		case "ttl":
			return newTTL
		case "sync", "sync-gap", "sync-late":
			return s.SyncAt.Equal(s.At)
		}
		return true
	})
}

var rank = map[string]int{Critical: 0, Warning: 1, Info: 2}

const (
	skewLimit   = 4    // times the mean of the fragments of the table
	skewMinLoad = 1000 // operations per second on the table
	skewWindow  = 5 * time.Minute
)

// TableLoad is the load of a table over a time, all replicas together.
type TableLoad struct {
	Load
	// Skew is the load of the busiest fragment divided by the mean over the
	// fragments, 0 when the load is too low to say.
	Skew    float64
	Busiest int
}

// TableLoads returns the mean load by table, over the samples in which a node
// was not paused.
func TableLoads(h Heat) map[string]TableLoad {
	type key struct {
		table    string
		fragment int
	}
	byFragment := map[key]float64{}
	out := map[string]TableLoad{}
	paused := h.pausedTicks()
	for _, t := range h.Ticks {
		for k, l := range t.Loads {
			n := float32(len(h.Ticks) - paused[k.Node])
			l = Load{l.Reads / n, l.Inserts / n, l.Updates / n, l.Deletes / n, l.Scans / n}
			x := out[k.Table]
			x.add(l)
			out[k.Table] = x
			if k.Fragment >= 0 {
				byFragment[key{k.Table, k.Fragment}] += float64(l.total())
			}
		}
	}
	for k, load := range byFragment {
		x := out[k.table]
		count := h.Fragments[k.table]
		if x.total() < skewMinLoad || count < 2 {
			continue
		}
		if s := load * float64(count) / float64(x.total()); s > x.Skew {
			x.Skew, x.Busiest = s, k.fragment
			out[k.table] = x
		}
	}
	return out
}

// skewed also returns when the load was read last.
func (c *Collector) skewed() (found []Finding, at time.Time) {
	h := c.Heat(skewWindow)
	for table, l := range TableLoads(h) {
		if table == "" || l.Skew < skewLimit {
			continue
		}
		found = append(found, Finding{Rule: "skew", Subject: table, Severity: Info, Page: "heatmap",
			Title:  "One fragment of " + TableTitle(table) + " takes most of its load",
			Value:  fmt.Sprintf("fragment %d has %.1f times the mean", l.Busiest, l.Skew),
			Limit:  fmt.Sprintf("limit: %d times", skewLimit),
			Action: "Many requests may use the same partition key. The heatmap shows since when."})
	}
	return found, h.At
}

// TableTitle turns the internal name database/def/table into database.table.
func TableTitle(fq string) string {
	p := strings.SplitN(fq, "/", 3)
	if len(p) != 3 {
		return fq
	}
	return p[0] + "." + p[2]
}
