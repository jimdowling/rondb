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

// Package collector samples a cluster in the background and keeps the recent
// history in memory.
package collector

import (
	"context"
	"log/slog"
	"maps"
	"math"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/config"
	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/sources"
)

const (
	Interval    = 10 * time.Second
	maxInterval = 10 * time.Minute
	slowSample  = 2 * time.Second
	// fastToRecover samples in a row bring a doubled interval back.
	fastToRecover = 5
	staleAfter    = 3
	// eventsKept is the number of cluster log lines in memory.
	eventsKept = 5000
)

var nan = math.NaN()

func itoa(i int) string { return strconv.Itoa(i) }

func formatBound(f float64) string { return strconv.FormatFloat(f, 'g', -1, 64) }

// Source is the last answer of one kind of server.
type Source[T any] struct {
	Data     *T // nil before the first answer
	At       time.Time
	Error    string // of the last attempt
	Interval time.Duration
	now      time.Time
	tried    bool // in the last sample
}

func (s Source[T]) latest() *T { return s.Data }

// fresh is the data when it is not older than three intervals.
func (s Source[T]) fresh() *T {
	if s.Data == nil || s.now.Sub(s.At) > staleAfter*s.Interval+slowSample {
		return nil
	}
	return s.Data
}

type linkKey struct{ from, to int }

// State is one consistent view of the cluster. It is not changed after it was
// published.
type State struct {
	At         time.Time
	Management Source[[]sources.ManagementServer]
	NDB        Source[sources.NDBSample]
	MySQL      Source[[]sources.MySQLServer]
	REST       Source[[]sources.RESTServer]
	LakeSync   Source[[]sources.SyncServer]
	// Sync has the tables that lakeSync copies.
	Sync []SyncTable
	// SyncAt is when a lakeSync server last answered.
	SyncAt time.Time
	// SyncSince is when the copied rows began to be counted, SyncGap a note
	// about a time without numbers.
	SyncSince *time.Time
	SyncGap   string
	LinkRates map[linkKey]float64
	// Reconnected holds when a link was last seen to have connected again.
	Reconnected map[linkKey]time.Time
	Topology    Topology
	Findings    []Finding
	Verdict     string
}

// FreshNDB is nil when ndbinfo was not read recently.
func (s *State) FreshNDB() *sources.NDBSample { return s.NDB.fresh() }

type Collector struct {
	cfg     *config.Config
	cluster sources.Cluster
	now     func() time.Time

	mu      sync.RWMutex
	state   *State
	history *History
	lat     *latencies
	heat    *heat
	events  *events
	quotas  Source[sources.QuotaSample]
	ttl     *ttlState

	// Only used by the sampling goroutine.
	rates       *rates
	groups      map[int]int
	reconnected map[linkKey]time.Time
	holder      *holder
	skewAt      time.Time
	quotaAt     time.Time
	ttlAt       time.Time
	sync        *syncState
	pace        pace
	nextNDB     time.Time
	// ndbValues fill the samples between two readings of ndbinfo when these
	// have become rarer than the samples.
	ndbValues map[string]float64
}

func New(cfg *config.Config, cluster sources.Cluster) *Collector {
	return &Collector{cfg: cfg, cluster: cluster, now: time.Now, history: NewHistory(),
		lat: &latencies{rates: newRates()}, heat: newHeat(), events: &events{}, ttl: newTTLState(), sync: newSyncState(), rates: newRates(),
		groups: map[int]int{}, reconnected: map[linkKey]time.Time{}, holder: newHolder(),
		pace: pace{base: Interval, current: Interval}}
}

// Prefill fills the history up to now as if the collector had run for d.
// clock is told the moment that the cluster has to answer for.
func (c *Collector) Prefill(ctx context.Context, d time.Duration, clock func(time.Time)) {
	end := time.Now()
	at := end.Add(-d)
	c.now = func() time.Time { return at }
	for i := 0; at.Before(end); i++ {
		clock(at)
		c.Sample(ctx)
		if i%int(quotaInterval/Interval) == 0 {
			c.SampleQuotas(ctx)
		}
		if len(c.cfg.REST.Addresses) > 0 && i%int(ttlInterval/Interval) == 0 {
			c.SampleTTL(ctx)
		}
		if i%int(heatInterval/Interval) == 0 {
			c.SampleFragments(ctx)
		}
		at = at.Add(Interval)
	}
	c.now = time.Now
	clock(time.Time{})
}

// Run samples until ctx ends.
func (c *Collector) Run(ctx context.Context) {
	slog.Info("sampling", "interval", Interval, "history", historyTicks*Interval,
		"historyLimitBytes", MaxSeries*historyTicks*4, "fragmentSamplesLimitBytes", heatLimitBytes)
	var wg sync.WaitGroup
	wg.Go(func() { c.runFragments(ctx) })
	if len(c.cfg.Management.Addresses) > 0 {
		wg.Go(func() { c.runEvents(ctx) })
		wg.Go(func() { c.runQuotas(ctx) })
	}
	if len(c.cfg.REST.Addresses) > 0 {
		wg.Go(func() { c.runTTL(ctx) })
	}
	t := time.NewTicker(Interval)
	defer t.Stop()
	for {
		c.Sample(ctx)
		select {
		case <-ctx.Done():
			wg.Wait()
			return
		case <-t.C:
		}
	}
}

// State returns nil before the first sample.
func (c *Collector) State() *State {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.state
}

func (c *Collector) Config() *config.Config { return c.cfg }

func (c *Collector) Window(d time.Duration, pick func(string) string) Series {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.history.Window(d, c.now(), pick)
}

func (c *Collector) Latency(d time.Duration) map[string]Latency {
	c.mu.RLock()
	defer c.mu.RUnlock()
	now := c.now()
	return c.lat.window(now.Add(-d), now)
}

// Sample reads all sources once and publishes the new state.
func (c *Collector) Sample(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	start := c.now()
	var (
		wg    sync.WaitGroup
		mgmt  []sources.ManagementServer
		ndb   *sources.NDBSample
		err   error
		took  time.Duration
		mysql []sources.MySQLServer
		rest  []sources.RESTServer
		lake  []sources.SyncServer
	)
	ndbDue := !start.Before(c.nextNDB)
	if len(c.cfg.Management.Addresses) > 0 {
		wg.Go(func() { mgmt = c.cluster.Management(ctx) })
	}
	if len(c.cfg.REST.Addresses) > 0 {
		wg.Go(func() { rest = c.cluster.REST(ctx) })
	}
	if len(c.cfg.LakeSync.Addresses) > 0 {
		wg.Go(func() { lake = c.cluster.Sync(ctx) })
	}
	wg.Go(func() { mysql = c.cluster.MySQL(ctx) })
	if ndbDue {
		wg.Go(func() {
			ndb, err = c.cluster.NDB(ctx)
			took = c.now().Sub(start)
		})
	}
	wg.Wait()
	if ctx.Err() != nil && ctx.Err() != context.DeadlineExceeded {
		return
	}

	old := c.State()
	if old == nil {
		old = &State{}
	}
	now := c.now()
	s := &State{At: now,
		Management: update(old.Management, now, len(mgmt) > 0, &mgmt, "", Interval),
		MySQL:      update(old.MySQL, now, len(mysql) > 0, &mysql, "", Interval),
		REST:       update(old.REST, now, len(rest) > 0, &rest, "", Interval),
		LakeSync:   update(old.LakeSync, now, len(lake) > 0, &lake, "", Interval),
		NDB:        old.NDB,
		LinkRates:  old.LinkRates,
	}
	s.NDB.now, s.NDB.tried = now, false
	values := map[string]float64{}
	if ndbDue {
		msg := ""
		if err != nil {
			msg = err.Error()
		} else {
			took = ndb.Took
		}
		// Waiting for MySQL servers that are gone says nothing about ndbinfo.
		if err == nil || slices.ContainsFunc(mysql, func(m sources.MySQLServer) bool { return m.Error == "" }) {
			c.pace.next(took)
		}
		// A little less than the interval: the ticker is not exact.
		c.nextNDB = start.Add(c.pace.current - Interval/2)
		s.NDB = update(old.NDB, now, err == nil, ndb, msg, c.pace.current)
	}
	switch {
	case ndbDue && err == nil:
		s.LinkRates = c.observeNDB(ndb, values)
		c.ndbValues = maps.Clone(values)
	case ndbDue:
		c.ndbValues = nil
	default:
		maps.Copy(values, c.ndbValues)
	}
	s.Reconnected = make(map[linkKey]time.Time, len(c.reconnected))
	for k, v := range c.reconnected {
		s.Reconnected[k] = v
	}
	c.observeMySQL(now, mysql, values)
	c.observeREST(now, rest, values)
	if s.Sync, s.SyncAt = c.observeSync(now, lake, values), now; s.Sync == nil {
		s.Sync, s.SyncAt = notKnown(old.Sync), old.SyncAt
	}
	if since := c.sync.copied.since; !since.IsZero() {
		s.SyncSince, s.SyncGap = &since, c.sync.copied.gap(now)
	}
	c.rates.forget(now, time.Hour)
	s.Topology = buildTopology(c.cfg, s, c.groups)
	s.Findings, s.Verdict = c.evaluateHeld(now, s)

	c.mu.Lock()
	defer c.mu.Unlock()
	c.state = s
	c.history.Append(now, values)
	c.lat.observe(now, rest)
	c.lat.rates.forget(now, time.Hour)
}

// at is when the counters of a server were read. now is when the slowest
// source of the sample answered.
func at(s sources.Server, now time.Time) time.Time {
	if s.At.IsZero() {
		return now
	}
	return s.At
}

// counterID tells a server from another one that got its name later.
func counterID(s sources.Server) string { return s.Name + "@" + s.Address }

func update[T any](old Source[T], now time.Time, ok bool, data *T, msg string, interval time.Duration) Source[T] {
	s := old
	s.now, s.Error, s.Interval, s.tried = now, msg, interval, true
	if ok {
		s.Data, s.At = data, now
	}
	return s
}

func (c *Collector) observeNDB(s *sources.NDBSample, values map[string]float64) map[linkKey]float64 {
	started := map[int]int64{} // uptime of the started nodes
	for _, n := range s.Nodes {
		if ndbState(n.Status) == Up {
			started[n.NodeID] = n.Uptime
		}
	}
	rows := map[string]map[int]bool{}
	for _, r := range s.Counters {
		if rows[r.Name] == nil {
			rows[r.Name] = map[int]bool{}
		}
		rows[r.Name][r.NodeID] = true
	}
	names := map[string]string{"READS": "reads", "WRITES": "writes", "COMMITS": "commits", "ABORTS": "aborts",
		"TABLE_SCANS": "scans", "RANGE_SCANS": "scans"}
	perNode := map[string]map[int]float64{}
	gap := map[string]bool{}
	for _, r := range s.Counters {
		up, ok := started[r.NodeID]
		name := names[r.Name]
		if !ok || name == "" {
			continue
		}
		// The start time of the node, coarse: uptime and clock are not read
		// at the same moment.
		epoch := c.epoch("epoch."+itoa(r.NodeID), up, s.Time)
		if perNode[name] == nil {
			perNode[name] = map[int]float64{}
		}
		v, ok := c.rates.rate("tc."+itoa(r.NodeID)+"."+r.Name, r.Value, epoch, s.Time)
		if !ok {
			gap[name] = true
			continue
		}
		perNode[name][r.NodeID] += v
	}
	// The sum over some of the nodes would look like a drop in load.
	for name, nodes := range rows {
		for id := range started {
			if !nodes[id] {
				gap[names[name]] = true
			}
		}
	}
	for name, nodes := range perNode {
		if gap[name] {
			continue
		}
		total := 0.0
		for id, v := range nodes {
			values["node."+itoa(id)+"."+name] = v
			total += v
		}
		values["cluster."+name] = total
	}
	busy := map[int][]float64{}
	for _, r := range s.CPU {
		busy[r.NodeID] = append(busy[r.NodeID], float64(r.User+r.System))
	}
	for id, l := range busy {
		sum := 0.0
		for _, v := range l {
			sum += v
		}
		values["cpu."+itoa(id)+".mean"] = sum / float64(len(l))
		values["cpu."+itoa(id)+".busiest"] = slices.Max(l)
	}
	for _, r := range s.Memory {
		if r.Type == "Data memory" && r.Total > 0 {
			values["mem."+itoa(r.NodeID)] = 100 * r.Used / r.Total
		}
	}
	redo := map[int]float64{}
	for _, r := range s.LogSpaces {
		if r.Type == "REDO" && r.Total > 0 {
			redo[r.NodeID] = max(redo[r.NodeID], 100*r.Used/r.Total)
		}
	}
	for id, v := range redo {
		values["redo."+itoa(id)] = v
	}
	out := map[linkKey]float64{}
	for _, l := range s.Links {
		k := linkKey{l.NodeID, l.RemoteID}
		key := "link." + itoa(l.NodeID) + "." + itoa(l.RemoteID)
		if p, seen := c.rates.prev[key]; seen && p.epoch < l.ConnectCount && p.epoch > 0 {
			c.reconnected[k] = s.Time
		}
		// The counters of a link start again when it connects.
		if v, ok := c.rates.rate(key, l.BytesSent, l.ConnectCount, s.Time); ok && l.Status == "CONNECTED" {
			out[k] = v
		}
	}
	for k, at := range c.reconnected {
		if s.Time.Sub(at) > time.Hour {
			delete(c.reconnected, k)
		}
	}
	return out
}

// epoch changes when the process was started again since the last sample.
func (c *Collector) epoch(key string, uptime int64, at time.Time) int64 {
	p, seen := c.rates.prev[key]
	epoch := p.epoch
	if seen && p.at.Equal(at) {
		return epoch
	}
	if seen && uptime < int64(p.value) {
		epoch++
	}
	c.rates.prev[key] = reading{value: float64(uptime), epoch: epoch, at: at}
	return epoch
}

func (c *Collector) observeMySQL(now time.Time, servers []sources.MySQLServer, values map[string]float64) {
	for _, m := range servers {
		if m.Error != "" {
			continue
		}
		id, read := "mysql."+counterID(m.Server), at(m.Server, now)
		epoch := c.epoch(id+".epoch", int64(m.Uptime.Seconds()), read)
		if v, ok := c.rates.rate(id, m.Questions, epoch, read); ok {
			values["mysql."+m.Name+".questions"] = v
		}
		values["mysql."+m.Name+".connections"] = float64(m.ThreadsConnected)
	}
}

// internalEndpoints are called by probes and by the dashboard itself.
var internalEndpoints = map[string]bool{"health": true, "ping": true, "metrics": true}

func (c *Collector) observeREST(now time.Time, servers []sources.RESTServer, values map[string]float64) {
	sums, gap := map[string]float64{}, map[string]bool{}
	for _, s := range servers {
		if s.Metrics == nil {
			if s.Error == "" { // it serves requests that are not counted here
				gap["rest.requests"], gap["rest.errors"] = true, true
			}
			continue
		}
		values["rest."+s.Name+".connections"] = s.Metrics.Connections
		id, read := "rest."+counterID(s.Server), at(s.Server, now)
		last, seen := c.rates.prev[id]
		c.rates.prev[id] = reading{at: read}
		for ep, codes := range s.Metrics.Responses {
			if internalEndpoints[ep] {
				continue
			}
			requests, errors := "endpoint."+ep+".requests", "endpoint."+ep+".errors"
			totals := []string{requests}
			failures := []string{errors}
			if ep != sources.Rondis {
				totals = append(totals, "rest.requests", "rest."+s.Name+".requests")
				failures = append(failures, "rest.errors")
			}
			for code, n := range codes {
				if code == "fast_path" {
					continue
				}
				key := id + "." + ep + "." + code
				if _, ok := c.rates.prev[key]; !ok && seen {
					// The first response of its kind since the last sample.
					c.rates.prev[key] = reading{at: last.at}
				}
				v, ok := c.rates.rate(key, n, 0, read)
				failed := 0.0
				if code != "200" {
					failed = v
				}
				for _, k := range totals {
					sums[k] += v
					gap[k] = gap[k] || !ok
				}
				for _, k := range failures {
					sums[k] += failed
					gap[k] = gap[k] || !ok
				}
			}
		}
	}
	for k, v := range sums {
		if !gap[k] {
			values[k] = v
		}
	}
}

// pace doubles the interval of a sample that takes too long.
type pace struct {
	base, current time.Duration
	fast          int
}

func (p *pace) next(took time.Duration) time.Duration {
	if took > slowSample {
		p.fast = 0
		p.current = min(2*p.current, maxInterval)
	} else if p.fast++; p.fast >= fastToRecover {
		p.current = p.base
	}
	return p.current
}
