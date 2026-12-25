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
	"math"
	"slices"
	"time"

	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/sources"
)

// latencies keeps, per sample and endpoint, how many requests fell into each
// bucket, summed over the REST servers. Endpoints have different bucket
// bounds and are never merged.
type latencies struct {
	rates *rates
	ring  []latencyTick
}

type latencyTick struct {
	at        time.Time
	endpoints map[string]*buckets
}

type buckets struct {
	bounds []float64
	counts []float32 // cumulative over the bounds
	sum    float64
}

func (l *latencies) observe(at time.Time, servers []sources.RESTServer) {
	t := latencyTick{at: at, endpoints: map[string]*buckets{}}
	for _, s := range servers {
		if s.Metrics == nil {
			continue
		}
		for ep, h := range s.Metrics.Latency {
			l.add(&t, counterID(s.Server)+"\x00"+ep, ep, h, at)
		}
	}
	l.ring = append(l.ring, t)
	if len(l.ring) > historyTicks {
		l.ring = slices.Delete(l.ring, 0, 1)
	}
}

func (l *latencies) add(t *latencyTick, key, ep string, h *sources.Histogram, at time.Time) {
	if len(h.Counts) == 0 {
		return
	}
	last := len(h.Counts) - 1
	p, seen := l.rates.prev[key+"\x00total"]
	// After a longer silence the requests belong to no known time.
	restarted := seen && (h.Counts[last] < p.value || at.Sub(p.at) > staleAfter*Interval+slowSample)
	l.rates.prev[key+"\x00total"] = reading{value: h.Counts[last], at: at}
	deltas := make([]float32, len(h.Counts))
	complete := !restarted
	for i, c := range h.Counts {
		d, _, ok := l.rates.delta(key+"\x00"+formatBound(h.Bounds[i]), c, 0, at)
		complete = complete && ok
		deltas[i] = float32(d)
	}
	sum, _, ok := l.rates.delta(key+"\x00sum", h.Sum, 0, at)
	if !complete || !ok {
		return
	}
	b := t.endpoints[ep]
	if b == nil {
		t.endpoints[ep] = &buckets{bounds: h.Bounds, counts: deltas, sum: sum}
		return
	}
	// Servers of different versions can have different bounds: count the first.
	if !slices.Equal(b.bounds, h.Bounds) {
		return
	}
	for i := range deltas {
		b.counts[i] += deltas[i]
	}
	b.sum += sum
}

// Latency of the successful requests of one endpoint, in milliseconds.
type Latency struct {
	Requests float64 `json:"requests"`
	Mean     Num     `json:"mean"`
	P50      Num     `json:"p50"`
	P95      Num     `json:"p95"`
	P99      Num     `json:"p99"`
}

func (l *latencies) window(from, to time.Time) map[string]Latency {
	total := map[string]*buckets{}
	cum := map[string][]float64{}
	for _, t := range l.ring {
		if t.at.Before(from) || t.at.After(to) {
			continue
		}
		for ep, b := range t.endpoints {
			if total[ep] == nil {
				total[ep] = &buckets{bounds: b.bounds}
				cum[ep] = make([]float64, len(b.bounds))
			}
			if !slices.Equal(total[ep].bounds, b.bounds) {
				continue
			}
			total[ep].sum += b.sum
			for i, c := range b.counts {
				cum[ep][i] += float64(c)
			}
		}
	}
	out := map[string]Latency{}
	for ep, b := range total {
		c := cum[ep]
		n := c[len(c)-1]
		q := func(p float64) Num { return Num(1000 * sources.Quantile(p, b.bounds, c)) }
		mean := math.NaN()
		if n > 0 {
			mean = 1000 * b.sum / n
		}
		out[ep] = Latency{Requests: n, Mean: Num(mean), P50: q(.5), P95: q(.95), P99: q(.99)}
	}
	return out
}
