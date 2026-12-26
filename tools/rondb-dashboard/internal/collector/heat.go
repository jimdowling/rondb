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
	"log/slog"
	"maps"
	"sort"
	"strings"
	"time"

	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/sources"
)

const (
	heatInterval = time.Minute
	heatTicks    = 360 // 6 h
	// busiest is the number of fragment replicas kept per sample. The others
	// are added up per table.
	busiest = 1000
	// heatLimitBytes: a cell with its map entry takes about 80 bytes. Only
	// the tables of the busy fragments have a remainder of their own.
	heatLimitBytes = heatTicks * (2*busiest + 1) * 80
)

// FragmentKey is one replica of one fragment. Fragment and Node are -1 for
// the remaining fragments of a table. An empty Table stands for all tables
// without a busy fragment.
type FragmentKey struct {
	Table    string
	Fragment int
	Node     int
}

// Load is per second.
type Load struct {
	Reads, Inserts, Updates, Deletes, Scans float32
}

func (l Load) total() float32 { return l.Reads + l.Inserts + l.Updates + l.Deletes + l.Scans }

func (l *Load) add(o Load) {
	l.Reads += o.Reads
	l.Inserts += o.Inserts
	l.Updates += o.Updates
	l.Deletes += o.Deletes
	l.Scans += o.Scans
}

type HeatTick struct {
	At    time.Time
	Loads map[FragmentKey]Load
	// Paused lists the nodes left out of this sample because they started or
	// recovered: the copy of fragments counts as scans.
	Paused []int
}

type heat struct {
	prev  map[fragmentCounter]fragmentReading
	ticks []HeatTick
	pace  pace
	err   string
	at    time.Time
	// fragments is the number of fragments by table.
	fragments map[string]int
	// Of the last sample: the nodes in it, and those that took part in a copy.
	nodes, copying map[int]bool
	// written has the writes of the tables that are copied to Iceberg.
	written map[string][]written
	// followed is since when written has all writes of a table.
	followed map[string]time.Time
	// restarted are the nodes that started again in the last sample.
	restarted map[int]bool
}

// fragmentCounter is what RonDB keeps one set of counters for.
type fragmentCounter struct{ node, instance, table, fragment int }

type fragmentReading struct {
	// reads, inserts, updates, deletes, scans
	values  [5]float64
	commits float64
	at      time.Time
}

func newHeat() *heat {
	return &heat{prev: map[fragmentCounter]fragmentReading{}, written: map[string][]written{}, followed: map[string]time.Time{}, pace: pace{base: heatInterval, current: heatInterval}}
}

// Heat is the recent load per fragment.
type Heat struct {
	Ticks    []HeatTick
	Interval time.Duration
	Error    string
	At       time.Time
	// Fragments is the number of fragments by table, idle ones included.
	Fragments map[string]int
}

// pausedTicks counts by node the samples without a rate.
func (h Heat) pausedTicks() map[int]int {
	n := map[int]int{}
	for _, t := range h.Ticks {
		for _, id := range t.Paused {
			n[id]++
		}
	}
	return n
}

func (c *Collector) Heat(d time.Duration) Heat {
	c.mu.RLock()
	defer c.mu.RUnlock()
	from := c.now().Add(-d)
	i := sort.Search(len(c.heat.ticks), func(i int) bool { return !c.heat.ticks[i].At.Before(from) })
	return Heat{Ticks: append([]HeatTick(nil), c.heat.ticks[i:]...), Interval: c.heat.pace.current,
		Error: c.heat.err, At: c.heat.at, Fragments: c.heat.fragments}
}

func (c *Collector) runFragments(ctx context.Context) {
	for {
		wait := c.SampleFragments(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// SampleFragments reads the load per fragment once and returns when to do it again.
func (c *Collector) SampleFragments(ctx context.Context) time.Duration {
	s := c.State()
	if s == nil {
		return time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	sample, err := c.cluster.FragmentLoad(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	h := c.heat
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return 0
		}
		if h.err == "" {
			slog.Warn("load per fragment cannot be read", "error", err)
		}
		h.err = err.Error()
		return h.pace.current
	}
	h.err = ""
	first := h.at.IsZero()
	if !first && len(s.Sync) > 0 {
		follow := make(map[string]bool, len(s.Sync))
		for _, t := range s.Sync {
			database, table, _ := strings.Cut(t.Name, ".")
			follow[database+"/def/"+table] = true
		}
		h.observeWrites(sample, h.restarts(sample.Time, s, c.state), follow)
	}
	tick := h.observe(sample, s, c.state)
	h.at = sample.Time
	if !first {
		h.ticks = append(h.ticks, tick)
	}
	if len(h.ticks) > heatTicks {
		h.ticks = append([]HeatTick(nil), h.ticks[1:]...)
	}
	for k, r := range h.prev {
		if sample.Time.Sub(r.at) > time.Hour {
			delete(h.prev, k)
		}
	}
	return h.pace.next(sample.Took)
}

// copies returns the nodes that copied fragments since the last sample. A node
// that starts copies its fragments from the others of its group.
func (h *heat) copies(at time.Time, states ...*State) map[int]bool {
	out := map[int]bool{}
	restarted := h.restarts(at, states...)
	for _, s := range states {
		for _, g := range s.Topology.NodeGroups {
			for _, n := range g.Nodes {
				if !restarted[n.ID] {
					continue
				}
				for _, other := range g.Nodes {
					if other.State == Up || other.State == Starting {
						out[other.ID] = true
					}
				}
			}
		}
	}
	return out
}

// restarts returns the nodes that start, or started since the last sample.
func (h *heat) restarts(at time.Time, states ...*State) map[int]bool {
	out := map[int]bool{}
	for _, s := range states {
		for _, g := range s.Topology.NodeGroups {
			for _, n := range g.Nodes {
				if n.State == Starting || !h.at.IsZero() && n.State == Up && n.Uptime > 0 && time.Duration(n.Uptime)*time.Second <= at.Sub(h.at) {
					out[n.ID] = true
				}
			}
		}
	}
	return out
}

// observe takes the state from before and after the sample was read.
func (h *heat) observe(s *sources.FragmentSample, before, after *State) HeatTick {
	tick := HeatTick{At: s.Time, Loads: map[FragmentKey]Load{}}
	copying := h.copies(s.Time, before, after)
	paused := maps.Clone(copying)
	maps.Copy(paused, h.copying) // the end of a copy is in this sample
	h.copying = copying
	nodes := map[int]bool{}
	for _, r := range s.Rows {
		nodes[r.NodeID] = true
		if !h.nodes[r.NodeID] {
			paused[r.NodeID] = true
		}
	}
	h.nodes = nodes

	fragments := map[string]map[int]bool{}
	all := map[FragmentKey]Load{}
	for _, r := range s.Rows {
		name := r.Name
		if r.Parent != "" {
			name = r.Parent
		}
		if fragments[name] == nil {
			fragments[name] = map[int]bool{}
		}
		fragments[name][r.Fragment] = true

		id := fragmentCounter{r.NodeID, r.Instance, r.TableID, r.Fragment}
		now := fragmentReading{[5]float64{r.Reads, r.Inserts, r.Updates + r.Writes, r.Deletes, r.Scans}, r.Commits, s.Time}
		last, seen := h.prev[id]
		h.prev[id] = now
		seconds := s.Time.Sub(last.at).Seconds()
		if !seen || seconds <= 0 || paused[r.NodeID] {
			continue
		}
		var rate [5]float32
		for i, v := range now.values {
			rate[i] = float32(max(0, v-last.values[i]) / seconds)
		}
		l := Load{rate[0], rate[1], rate[2], rate[3], rate[4]}
		if l.total() == 0 {
			continue
		}
		k := FragmentKey{Table: name, Fragment: r.Fragment, Node: r.NodeID}
		x := all[k]
		x.add(l)
		all[k] = x
	}
	h.fragments = make(map[string]int, len(fragments))
	for t, f := range fragments {
		h.fragments[t] = len(f)
	}
	keys := make([]FragmentKey, 0, len(all))
	for k := range all {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return all[keys[i]].total() > all[keys[j]].total() })
	busy := map[string]bool{}
	for i, k := range keys {
		if i >= busiest {
			rest := FragmentKey{Fragment: -1, Node: -1}
			if busy[k.Table] {
				rest.Table = k.Table
			}
			x := tick.Loads[rest]
			x.add(all[k])
			tick.Loads[rest] = x
			continue
		}
		busy[k.Table] = true
		tick.Loads[k] = all[k]
	}
	for id := range paused {
		tick.Paused = append(tick.Paused, id)
	}
	sort.Ints(tick.Paused)
	return tick
}
