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
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/collector"
	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/sources"
)

var errNoSample = errors.New("the first sample is not there yet")

var nan = math.NaN()

// sourceState tells the UI how old the data of a page is and what is missing.
type sourceState struct {
	Name  string     `json:"name"`
	At    *time.Time `json:"at"`
	Stale bool       `json:"stale"`
	Error string     `json:"error,omitempty"`
}

type page struct {
	At      time.Time     `json:"at"`
	Sources []sourceState `json:"sources"`
	// Notes name parts of the page that have no data, and why.
	Notes []string `json:"notes"`
}

func newPage(st *collector.State) page {
	p := page{At: st.At, Notes: []string{}}
	add := func(name string, at time.Time, fresh bool, err string) {
		s := sourceState{Name: name, Stale: !fresh, Error: err}
		if !at.IsZero() {
			s.At = &at
		}
		p.Sources = append(p.Sources, s)
	}
	add("ndbinfo", st.NDB.At, st.FreshNDB() != nil, st.NDB.Error)
	if st.Topology.Management.Configured {
		add("management", st.Management.At, !st.Topology.Management.Stale, st.Management.Error)
	}
	add("mysql", st.MySQL.At, !st.Topology.MySQL.Stale, st.MySQL.Error)
	if st.Topology.REST.Configured {
		add("rest", st.REST.At, !st.Topology.REST.Stale, st.REST.Error)
	}
	if st.Topology.LakeSync.Configured {
		add("lakeSync", st.LakeSync.At, !st.Topology.LakeSync.Stale, st.LakeSync.Error)
	}
	if ndb := st.FreshNDB(); ndb != nil {
		p.missing(ndb.Missing)
		if st.NDB.Interval > collector.Interval {
			p.Notes = append(p.Notes, "Reading ndbinfo takes long, so it is read every "+st.NDB.Interval.String()+" now.")
		}
	} else {
		p.Notes = append(p.Notes, "The state of the data nodes cannot be read through a MySQL server: "+st.NDB.Error)
	}
	return p
}

func (p *page) missing(m map[string]string) {
	names := make([]string, 0, len(m))
	for t := range m {
		names = append(names, t)
	}
	slices.Sort(names)
	for _, t := range names {
		p.Notes = append(p.Notes, "ndbinfo."+t+" is not available: "+m[t])
	}
}

func (s *Server) state() (*collector.State, error) {
	if st := s.collector.State(); st != nil {
		return st, nil
	}
	return nil, errNoSample
}

type ready struct {
	Configured bool `json:"configured"`
	Ready      int  `json:"ready"`
	Expected   int  `json:"expected"`
	Stale      bool `json:"stale"`
}

func readyOf(t collector.Tier) ready { return ready{t.Configured, t.Ready, t.Expected, t.Stale} }

type memory struct {
	Node  string  `json:"node"`
	Used  float64 `json:"used"`
	Total float64 `json:"total"`
}

func (s *Server) overview(r *http.Request) (any, error) {
	st, err := s.state()
	if err != nil {
		return nil, err
	}
	d, err := minutes(r, 60, 60)
	if err != nil {
		return nil, err
	}
	t := st.Topology
	data := ready{Configured: true, Stale: st.Verdict == collector.VerdictUnknown}
	names := map[int]string{}
	for _, g := range t.NodeGroups {
		data.Ready += g.Started
		data.Expected += g.Expected
		for _, n := range g.Nodes {
			names[n.ID] = n.Name
		}
	}
	mem := []memory{}
	if ndb := st.FreshNDB(); ndb != nil {
		for _, m := range ndb.Memory {
			if m.Type == "Data memory" {
				mem = append(mem, memory{names[m.NodeID], m.Used, m.Total})
			}
		}
	}
	return struct {
		page
		Verdict    string              `json:"verdict"`
		Findings   []collector.Finding `json:"findings"`
		DataNodes  ready               `json:"dataNodes"`
		NodeGroups int                 `json:"nodeGroups"`
		Replicas   int                 `json:"replicas"`
		Management ready               `json:"management"`
		MySQL      ready               `json:"mysql"`
		REST       ready               `json:"rest"`
		LakeSync   ready               `json:"lakeSync"`
		Memory     []memory            `json:"memory"`
		Series     collector.Series    `json:"series"`
	}{newPage(st), st.Verdict, st.Findings, data, s.cfg.DataNodes.NodeGroups, s.cfg.DataNodes.ActiveReplicas,
		readyOf(t.Management), readyOf(t.MySQL), readyOf(t.REST), readyOf(t.LakeSync), mem,
		s.collector.Window(d, func(k string) string {
			if v, ok := strings.CutPrefix(k, "cluster."); ok {
				return v
			}
			if k == "rest.requests" || k == "rest.errors" {
				return k
			}
			return ""
		})}, nil
}

func (s *Server) topology(*http.Request) (any, error) {
	st, err := s.state()
	if err != nil {
		return nil, err
	}
	return struct {
		page
		collector.Topology
	}{newPage(st), st.Topology}, nil
}

type nodeDetail struct {
	collector.DataNode
	Group     int            `json:"group"`
	Memory    []sourceUse    `json:"memory"`
	Resources []resource     `json:"resources"`
	Threads   []thread       `json:"threads"`
	Redo      []sourceUse    `json:"redo"`
	Undo      []sourceUse    `json:"undo"`
	DiskPages *diskPages     `json:"diskPages"`
	Restart   *restartStatus `json:"restart"`
}

type sourceUse struct {
	Name  string  `json:"name"`
	Used  float64 `json:"used"`
	Total float64 `json:"total"`
}

type resource struct {
	Name     string  `json:"name"`
	Used     float64 `json:"used"`
	Reserved float64 `json:"reserved"`
	Max      float64 `json:"max"` // 0: no limit of its own
}

type thread struct {
	Number     int    `json:"number"`
	Name       string `json:"name"`
	User       int    `json:"user"`
	System     int    `json:"system"`
	BufferFull int    `json:"bufferFull"`
}

type diskPages struct {
	HitRatio collector.Num `json:"hitRatio"` // since the start of the node
	LogWaits float64       `json:"logWaits"`
}

type restartStatus struct {
	Status  string `json:"status"`
	Seconds int64  `json:"seconds"`
}

func (s *Server) nodes(r *http.Request) (any, error) {
	st, err := s.state()
	if err != nil {
		return nil, err
	}
	d, err := minutes(r, 60, 60)
	if err != nil {
		return nil, err
	}
	list := []*nodeDetail{}
	byID := map[int]*nodeDetail{}
	for _, g := range st.Topology.NodeGroups {
		for _, n := range g.Nodes {
			if n.State == collector.Unused {
				continue
			}
			x := &nodeDetail{DataNode: n, Group: g.ID, Memory: []sourceUse{}, Resources: []resource{}, Threads: []thread{},
				Redo: []sourceUse{}, Undo: []sourceUse{}}
			list = append(list, x)
			byID[n.ID] = x
		}
	}
	checkpoints := []sources.CheckpointRow{}
	if ndb := st.FreshNDB(); ndb != nil {
		fillNodes(byID, ndb)
		checkpoints = append(checkpoints, ndb.Checkpoints...)
	}
	type checkpoint struct {
		Status string `json:"status"`
		Tables int    `json:"tables"`
	}
	lcp := []checkpoint{}
	for _, c := range checkpoints {
		lcp = append(lcp, checkpoint(c))
	}
	return struct {
		page
		Nodes       []*nodeDetail    `json:"nodes"`
		Checkpoints []checkpoint     `json:"checkpoints"`
		Series      collector.Series `json:"series"`
	}{newPage(st), list, lcp, s.collector.Window(d, func(k string) string {
		for _, p := range []string{"cpu.", "mem.", "redo.", "node."} {
			if strings.HasPrefix(k, p) {
				return k
			}
		}
		return ""
	})}, nil
}

func fillNodes(byID map[int]*nodeDetail, ndb *sources.NDBSample) {
	for _, m := range ndb.Memory {
		if n := byID[m.NodeID]; n != nil {
			n.Memory = append(n.Memory, sourceUse{m.Type, m.Used, m.Total})
		}
	}
	for _, x := range ndb.Resources {
		if n := byID[x.NodeID]; n != nil {
			res := resource{Name: x.Name, Used: x.Used * sources.PageSize, Reserved: x.Reserved * sources.PageSize}
			if x.Max < sources.NoLimit {
				res.Max = x.Max * sources.PageSize
			}
			n.Resources = append(n.Resources, res)
		}
	}
	for _, c := range ndb.CPU {
		if n := byID[c.NodeID]; n != nil {
			n.Threads = append(n.Threads, thread{c.Thread, c.Name, c.User, c.System, c.BufferFull})
		}
	}
	for _, l := range ndb.LogSpaces {
		n := byID[l.NodeID]
		if n == nil {
			continue
		}
		u := sourceUse{"Part " + strconv.Itoa(l.Part), l.Used, l.Total}
		if l.Type == "REDO" {
			n.Redo = append(n.Redo, u)
		} else {
			n.Undo = append(n.Undo, u)
		}
	}
	for _, p := range ndb.DiskPages {
		if n := byID[p.NodeID]; n != nil {
			d := &diskPages{LogWaits: p.LogWaits}
			d.HitRatio = collector.Num(100 * (p.DirectHits + p.WaitQueue) / (p.DirectHits + p.WaitQueue + p.WaitIO))
			n.DiskPages = d
		}
	}
	for _, x := range ndb.Restarts {
		if n := byID[x.NodeID]; n != nil {
			n.Restart = &restartStatus{x.Status, x.TotalSecs}
		}
	}
	for _, n := range byID {
		slices.SortFunc(n.Threads, func(a, b thread) int { return a.Number - b.Number })
		slices.SortFunc(n.Resources, func(a, b resource) int { return cmp.Compare(b.Used, a.Used) })
	}
}

type mysqlServer struct {
	collector.TierServer
	Connections *int64     `json:"connections"`
	Running     *int64     `json:"running"`
	Statements  string     `json:"statements"` // "" or why it supplies none
	Since       *time.Time `json:"since"`
	Dropped     float64    `json:"dropped"`
}

type statement struct {
	Schema   string        `json:"schema"`
	Digest   string        `json:"digest"`
	Text     string        `json:"text"`
	Count    float64       `json:"count"`
	TotalMs  float64       `json:"totalMs"`
	MeanMs   collector.Num `json:"meanMs"`
	MaxMs    float64       `json:"maxMs"`
	Examined float64       `json:"examined"`
	Sent     float64       `json:"sent"`
	Affected float64       `json:"affected"`
	Errors   float64       `json:"errors"`
	First    time.Time     `json:"first"`
	Last     time.Time     `json:"last"`
	Servers  []string      `json:"servers"`
}

func (s *Server) mysql(r *http.Request) (any, error) {
	st, err := s.state()
	if err != nil {
		return nil, err
	}
	d, err := minutes(r, 60, 60)
	if err != nil {
		return nil, err
	}
	all, err := cached(&s.cache, r.Context(), "statements", func(ctx context.Context) ([]sources.ServerStatements, error) {
		return s.cluster.Statements(ctx), nil
	})
	if err != nil {
		return nil, err
	}
	p := newPage(st)
	supplied := map[string]sources.ServerStatements{}
	for _, x := range all {
		supplied[x.Name] = x
	}
	now := map[string]sources.MySQLServer{}
	if st.MySQL.Data != nil {
		for _, x := range *st.MySQL.Data {
			now[x.Name] = x
		}
	}
	servers := []mysqlServer{}
	for _, t := range st.Topology.MySQL.Servers {
		m := mysqlServer{TierServer: t}
		if x := now[t.Name]; x.Error == "" && x.Name != "" {
			m.Connections, m.Running = &x.ThreadsConnected, &x.ThreadsRunning
		}
		x, ok := supplied[t.Name]
		switch {
		case !ok || x.Error != "":
			m.Statements = cmp.Or(x.Error, "no answer")
		case !x.Enabled:
			m.Statements = "performance_schema is turned off"
		default:
			if !x.Since.IsZero() {
				m.Since = &x.Since
			}
			m.Dropped = x.Dropped
			if len(x.Rows) == sources.MaxStatements && x.Total > len(x.Rows) {
				p.Notes = append(p.Notes, fmt.Sprintf("Of the %d statements of %s only the %d that took the most time are included.", x.Total, t.Name, len(x.Rows)))
			}
		}
		if m.Statements != "" {
			p.Notes = append(p.Notes, "The statements of "+t.Name+" are not included: "+m.Statements)
		}
		servers = append(servers, m)
	}
	return struct {
		page
		Tier       ready            `json:"tier"`
		Servers    []mysqlServer    `json:"servers"`
		Statements []statement      `json:"statements"`
		Series     collector.Series `json:"series"`
	}{p, readyOf(st.Topology.MySQL), servers, mergeStatements(all, r.URL.Query().Get("server")),
		s.collector.Window(d, func(k string) string {
			v, _ := strings.CutPrefix(k, "mysql.")
			if v == k {
				return ""
			}
			return v
		})}, nil
}

// mergeStatements adds up the same statement of several servers.
func mergeStatements(all []sources.ServerStatements, only string) []statement {
	by := map[string]*statement{}
	for _, srv := range all {
		if only != "" && srv.Name != only {
			continue
		}
		for _, x := range srv.Rows {
			if x.Digest == "" { // the row for everything beyond the size of the digest table
				continue
			}
			k := x.Schema + "\x00" + x.Digest
			m := by[k]
			if m == nil {
				m = &statement{Schema: x.Schema, Digest: x.Digest, Text: x.Text, First: x.FirstSeen, Last: x.LastSeen}
				by[k] = m
			}
			m.Count += x.Count
			m.TotalMs += x.TotalMs
			m.MaxMs = max(m.MaxMs, x.MaxMs)
			m.Examined += x.RowsExamined
			m.Sent += x.RowsSent
			m.Affected += x.RowsAffected
			m.Errors += x.Errors
			m.Servers = append(m.Servers, srv.Name)
			if x.FirstSeen.Before(m.First) {
				m.First = x.FirstSeen
			}
			if x.LastSeen.After(m.Last) {
				m.Last = x.LastSeen
			}
		}
	}
	out := make([]statement, 0, len(by))
	for _, m := range by {
		m.MeanMs = collector.Num(m.TotalMs / m.Count)
		out = append(out, *m)
	}
	slices.SortFunc(out, func(a, b statement) int {
		return cmp.Or(cmp.Compare(b.TotalMs, a.TotalMs), cmp.Compare(a.Digest, b.Digest))
	})
	return out[:min(len(out), 500)]
}

type restServer struct {
	collector.TierServer
	Connections  *float64                      `json:"connections"`
	Buffers      map[string]map[string]float64 `json:"buffers"`
	BufferEvents map[string]map[string]float64 `json:"bufferEvents"`
}

type endpoint struct {
	Name    string             `json:"name"`
	Latency *collector.Latency `json:"latency"`
}

func (s *Server) rest(r *http.Request) (any, error) {
	st, err := s.state()
	if err != nil {
		return nil, err
	}
	d, err := minutes(r, 60, 60)
	if err != nil {
		return nil, err
	}
	p := newPage(st)
	now := map[string]sources.RESTServer{}
	names := map[string]bool{}
	if st.REST.Data != nil {
		for _, x := range *st.REST.Data {
			now[x.Name] = x
			if x.MetricsError != "" {
				p.Notes = append(p.Notes, "The metrics of "+x.Name+" are not included: "+x.MetricsError)
			}
			if x.Metrics != nil {
				for ep := range x.Metrics.Latency {
					names[ep] = true
				}
			}
		}
	}
	servers := []restServer{}
	for _, t := range st.Topology.REST.Servers {
		x := restServer{TierServer: t}
		if t.State != collector.Up {
			p.Notes = append(p.Notes, t.Name+": "+t.Detail)
		}
		if m := now[t.Name].Metrics; m != nil {
			x.Connections, x.Buffers, x.BufferEvents = &m.Connections, m.Buffers, m.BufferEvents
		}
		servers = append(servers, x)
	}
	lat := s.collector.Latency(d)
	endpoints := []endpoint{}
	for ep := range names {
		e := endpoint{Name: ep}
		if l, ok := lat[ep]; ok {
			e.Latency = &l
		}
		endpoints = append(endpoints, e)
	}
	slices.SortFunc(endpoints, func(a, b endpoint) int { return cmp.Compare(a.Name, b.Name) })
	return struct {
		page
		Tier      ready            `json:"tier"`
		Servers   []restServer     `json:"servers"`
		Endpoints []endpoint       `json:"endpoints"`
		Series    collector.Series `json:"series"`
	}{p, readyOf(st.Topology.REST), servers, endpoints, s.collector.Window(d, func(k string) string {
		if strings.HasPrefix(k, "rest.") || strings.HasPrefix(k, "endpoint.") {
			return k
		}
		return ""
	})}, nil
}

func (s *Server) slowScans(r *http.Request) (any, error) {
	all, err := cached(&s.cache, r.Context(), "slow-scans", func(ctx context.Context) ([]sources.ServerSlowScans, error) {
		return s.cluster.SlowScans(ctx), nil
	})
	if err != nil {
		return nil, err
	}
	type server struct {
		Name        string  `json:"name"`
		Error       string  `json:"error"`
		Enabled     bool    `json:"enabled"`
		ThresholdUs float64 `json:"thresholdUs"`
		Total       float64 `json:"total"`
	}
	type scan struct {
		sources.SlowScan
		Server string `json:"server"`
	}
	servers, scans := []server{}, []scan{}
	for _, x := range all {
		servers = append(servers, server{x.Name, x.Error, x.Enabled, x.ThresholdUs, x.Total})
		for _, y := range x.Scans {
			scans = append(scans, scan{y, x.Name})
		}
	}
	slices.SortFunc(scans, func(a, b scan) int { return b.Time.Compare(a.Time) })
	return map[string]any{"servers": servers, "scans": scans}, nil
}

type tableRow struct {
	ID              int           `json:"id"`
	Database        string        `json:"database"`
	Name            string        `json:"name"`
	Memory          float64       `json:"memory"`
	Free            float64       `json:"free"`
	Disk            float64       `json:"disk"`
	Partitions      int           `json:"partitions"`
	ReadBackup      bool          `json:"readBackup"`
	FullyReplicated bool          `json:"fullyReplicated"`
	Reads           collector.Num `json:"reads"`
	Writes          collector.Num `json:"writes"`
	Scans           collector.Num `json:"scans"`
	Skew            float64       `json:"skew"`
	Busiest         int           `json:"busiest"`
}

const loadWindow = 15 * time.Minute

func (s *Server) tables(r *http.Request) (any, error) {
	st, err := s.state()
	if err != nil {
		return nil, err
	}
	t, err := cached(&s.cache, r.Context(), "tables", s.cluster.Tables)
	if err != nil {
		return nil, err
	}
	p := newPage(st)
	p.missing(t.Missing)
	ids := map[string]int{}
	for _, n := range t.Names {
		ids[collector.TableTitle(n.FQName)] = n.TableID
	}
	info := map[int]sources.TableInfo{}
	for _, i := range t.Info {
		info[i.TableID] = i
	}
	parts := map[int]map[int]bool{}
	for _, f := range t.Fragments {
		if parts[f.TableID] == nil {
			parts[f.TableID] = map[int]bool{}
		}
		parts[f.TableID][f.Partition] = true
	}
	heat := s.collector.Heat(loadWindow)
	if heat.Error != "" {
		p.Notes = append(p.Notes, "The load per table is not available: "+heat.Error)
	}
	loads := map[string]collector.TableLoad{}
	for k, l := range collector.TableLoads(heat) {
		loads[collector.TableTitle(k)] = l
	}
	// Tables without a busy fragment share one entry when there are many.
	_, others := loads[""]
	nan := collector.Num(nan)
	rows := make([]tableRow, 0, len(t.Usage))
	for _, u := range t.Usage {
		title := u.Database + "." + u.Table
		id := ids[title]
		l, ok := loads[title]
		reads, writes, scans := collector.Num(l.Reads), collector.Num(l.Inserts+l.Updates+l.Deletes), collector.Num(l.Scans)
		if len(heat.Ticks) == 0 || !ok && others {
			reads, writes, scans = nan, nan, nan
		}
		rows = append(rows, tableRow{ID: id, Database: u.Database, Name: u.Table, Memory: u.Memory, Free: u.FreeMemory,
			Disk: u.DiskMemory, Partitions: len(parts[id]), ReadBackup: info[id].ReadBackup, FullyReplicated: info[id].FullyReplicated,
			Reads: reads, Writes: writes, Scans: scans,
			Skew: l.Skew, Busiest: l.Busiest})
	}
	slices.SortFunc(rows, func(a, b tableRow) int {
		return cmp.Or(cmp.Compare(b.Memory, a.Memory), cmp.Compare(a.Name, b.Name))
	})
	return struct {
		page
		Tables      []tableRow `json:"tables"`
		LoadMinutes float64    `json:"loadMinutes"`
	}{p, rows, loadWindow.Minutes()}, nil
}

type heatRow struct {
	Table    string          `json:"table"`
	Fragment int             `json:"fragment"` // -1: the remaining fragments
	Node     int             `json:"node"`
	Mean     float64         `json:"mean"`
	Values   []collector.Num `json:"values"`
}

const heatRows = 200

func (s *Server) heatmap(r *http.Request) (any, error) {
	st, err := s.state()
	if err != nil {
		return nil, err
	}
	d, err := minutes(r, 60, 360)
	if err != nil {
		return nil, err
	}
	pick, ok := map[string]func(collector.Load) float32{
		"":       func(l collector.Load) float32 { return l.Reads + l.Inserts + l.Updates + l.Deletes + l.Scans },
		"reads":  func(l collector.Load) float32 { return l.Reads },
		"writes": func(l collector.Load) float32 { return l.Inserts + l.Updates + l.Deletes },
		"scans":  func(l collector.Load) float32 { return l.Scans },
	}[r.URL.Query().Get("metric")]
	if !ok {
		return nil, badRequest("unknown metric")
	}
	only := r.URL.Query().Get("table")
	h := s.collector.Heat(d)
	p := newPage(st)
	if h.Error != "" {
		p.Notes = append(p.Notes, "The load per fragment is not available: "+h.Error)
	}
	if h.Interval > time.Minute {
		p.Notes = append(p.Notes, "Reading the load per fragment takes long, so it is read every "+h.Interval.String()+" now.")
	}
	sums := map[collector.FragmentKey]float64{}
	tables := map[string]bool{}
	times := []int64{}
	for _, t := range h.Ticks {
		times = append(times, t.At.Unix())
		for k, l := range t.Loads {
			title := collector.TableTitle(k.Table)
			if title != "" {
				tables[title] = true
			}
			if v := float64(pick(l)); v != 0 && (only == "" || title == only) {
				sums[k] += v
			}
		}
	}
	keys := slices.SortedFunc(maps.Keys(sums), func(a, b collector.FragmentKey) int { return cmp.Compare(sums[b], sums[a]) })
	hidden := max(0, len(keys)-heatRows)
	list := make([]*heatRow, 0, len(keys)-hidden)
	for _, k := range keys[:len(keys)-hidden] {
		row := &heatRow{Table: cmp.Or(collector.TableTitle(k.Table), "Other tables"), Fragment: k.Fragment, Node: k.Node,
			Values: make([]collector.Num, len(h.Ticks))}
		read := 0
		for i, t := range h.Ticks {
			// A node without a rate because it recovers is a gap, not zero load.
			if slices.Contains(t.Paused, k.Node) {
				row.Values[i] = collector.Num(nan)
				continue
			}
			read++
			row.Values[i] = collector.Num(pick(t.Loads[k]))
		}
		row.Mean = sums[k] / float64(read)
		list = append(list, row)
	}
	slices.SortFunc(list, func(a, b *heatRow) int {
		return cmp.Or(cmp.Compare(a.Table, b.Table), cmp.Compare(uint(a.Fragment), uint(b.Fragment)), cmp.Compare(a.Node, b.Node))
	})
	names := make([]string, 0, len(tables))
	for t := range tables {
		names = append(names, t)
	}
	slices.Sort(names)
	return struct {
		page
		Times  []int64    `json:"times"`
		Rows   []*heatRow `json:"rows"`
		Hidden int        `json:"hidden"`
		Tables []string   `json:"tables"`
	}{p, times, list, hidden, names}, nil
}

type transactionRow struct {
	Node        int    `json:"node"`
	ID          string `json:"id"`
	State       string `json:"state"`
	Operations  int    `json:"operations"`
	Outstanding int    `json:"outstanding"`
	Inactive    int    `json:"inactive"`
	Client      string `json:"client"`
	Locks       int    `json:"locks"`
	Waiting     bool   `json:"waiting"`
}

type lockWait struct {
	Node       int    `json:"node"`
	Table      string `json:"table"`
	Fragment   int    `json:"fragment"`
	Row        string `json:"row"`
	Waiter     string `json:"waiter"`
	WaiterMode string `json:"waiterMode"`
	Operation  string `json:"operation"`
	WaitMs     int64  `json:"waitMs"`
	Holder     string `json:"holder"` // empty when it is not in the list
	HolderMode string `json:"holderMode"`
	// HolderWaits: the one ahead waits too, it is in the same queue.
	HolderWaits bool `json:"holderWaits"`
}

func (s *Server) transactions(r *http.Request) (any, error) {
	st, err := s.state()
	if err != nil {
		return nil, err
	}
	t, err := cached(&s.cache, r.Context(), "transactions", s.cluster.Transactions)
	if err != nil {
		return nil, err
	}
	p := newPage(st)
	p.missing(t.Missing)
	if t.Truncated {
		p.Notes = append(p.Notes, "There are more transactions or locks than are shown.")
	}
	clients := clientNames(&st.Topology)
	names := map[int]string{}
	for _, n := range t.Names {
		names[n.TableID] = collector.TableTitle(n.FQName)
	}
	type lockKey struct {
		node, instance int
		num            int64
	}
	byNum := map[lockKey]sources.Lock{}
	held, waiting := map[string]int{}, map[string]bool{}
	for _, l := range t.Locks {
		byNum[lockKey{l.NodeID, l.Instance, l.LockNum}] = l
		held[l.TransID]++
		if l.WaitingFor != 0 {
			waiting[l.TransID] = true
		}
	}
	waits := []lockWait{}
	for _, l := range t.Locks {
		if l.WaitingFor == 0 {
			continue
		}
		table := cmp.Or(names[l.TableID], "table "+strconv.Itoa(l.TableID))
		w := lockWait{Node: l.NodeID, Table: table, Fragment: l.Fragment, Row: l.RowID, Waiter: l.TransID, WaiterMode: l.Mode,
			Operation: l.Operation, WaitMs: l.DurationMs}
		if h, ok := byNum[lockKey{l.NodeID, l.Instance, l.WaitingFor}]; ok {
			w.Holder, w.HolderMode, w.HolderWaits = h.TransID, h.Mode, h.WaitingFor != 0
		}
		waits = append(waits, w)
	}
	slices.SortFunc(waits, func(a, b lockWait) int { return cmp.Compare(b.WaitMs, a.WaitMs) })
	rows := []transactionRow{}
	for _, x := range t.Transactions {
		rows = append(rows, transactionRow{Node: x.NodeID, ID: x.ID, State: x.State, Operations: x.Operations, Outstanding: x.Outstanding,
			Inactive: x.InactiveSeconds, Client: cmp.Or(clients[x.ClientNodeID], "node "+strconv.Itoa(x.ClientNodeID)),
			Locks: held[x.ID], Waiting: waiting[x.ID]})
	}
	return struct {
		page
		Taken        time.Time        `json:"taken"`
		Transactions []transactionRow `json:"transactions"`
		Waits        []lockWait       `json:"waits"`
	}{p, t.Time, rows, waits}, nil
}

func clientNames(t *collector.Topology) map[int]string {
	m := map[int]string{}
	for _, tier := range []collector.Tier{t.Management, t.MySQL, t.REST} {
		for _, s := range tier.Servers {
			for _, id := range s.NodeIDs {
				m[id] = s.Name
			}
		}
	}
	for _, c := range t.Others {
		for _, id := range c.NodeIDs {
			m[id] = strings.TrimSpace(c.Process + " " + c.Host)
		}
	}
	return m
}

func (s *Server) events(r *http.Request) (any, error) {
	after := int64(0)
	if v := r.URL.Query().Get("after"); v != "" {
		var err error
		if after, err = strconv.ParseInt(v, 10, 64); err != nil {
			return nil, badRequest("after must be a number")
		}
	}
	list, server, msg := s.collector.Events(after)
	return map[string]any{"events": list, "server": server, "error": msg,
		"configured": len(s.cfg.Management.Addresses) > 0}, nil
}
