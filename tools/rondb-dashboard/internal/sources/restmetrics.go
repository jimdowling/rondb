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

package sources

import (
	"math"
	"sort"
	"strconv"
	"strings"
)

// RESTMetrics is what the dashboard uses of /metrics of one REST server.
// Counters count since the start of the server.
type RESTMetrics struct {
	// Responses by endpoint and status: 200, 400, 500, other.
	Responses map[string]map[string]float64
	// Latency of the successful requests, by endpoint.
	Latency map[string]*Histogram

	Connections  float64
	NDBConnected bool
	NDBObjects   float64
	Buffers      map[string]map[string]float64 // pool, state
	BufferEvents map[string]map[string]float64 // pool, event
	MemoryLimit  float64
}

// Rondis is the entry of RESTMetrics.Responses for commands of the Redis
// protocol. They are not REST requests.
const Rondis = "Rondis"

// Histogram has cumulative counts per upper bound, in seconds.
type Histogram struct {
	Bounds []float64 // ascending, the last one is +Inf
	Counts []float64
	Sum    float64
}

// ParseRESTMetrics reads the Prometheus text format. Lines it does not know
// are skipped.
func ParseRESTMetrics(text string) *RESTMetrics {
	m := &RESTMetrics{
		Responses: map[string]map[string]float64{}, Latency: map[string]*Histogram{},
		Buffers: map[string]map[string]float64{}, BufferEvents: map[string]map[string]float64{},
	}
	for line := range strings.Lines(text) {
		name, l, v, ok := parseSample(strings.TrimSpace(line))
		if !ok {
			continue
		}
		endpoint := l["endpoint"]
		switch name {
		case "rdrs_endpoints_response_status_count":
			// The rest counts keys and rows per endpoint, not requests.
			switch {
			case l["api_type"] == "REST":
				put(m.Responses, endpoint, l["status"], v)
			case l["api_type"] == "Rondis":
				put(m.Responses, Rondis, "200", v)
			}
		case "http_request_duration_seconds_bucket":
			h := m.histogram(endpoint)
			if le, err := strconv.ParseFloat(l["le"], 64); err == nil {
				h.Bounds, h.Counts = append(h.Bounds, le), append(h.Counts, v)
			}
		case "http_request_duration_seconds_sum":
			m.histogram(endpoint).Sum = v
		case "rdrs_http_connection_count":
			m.Connections = v
		case "rdrs_rondb_connection_state":
			m.NDBConnected = v == 0
		case "rdrs_rondb_total_ndb_objects":
			m.NDBObjects = v
		case "rdrs_buffer_pool":
			put(m.Buffers, l["pool"], l["state"], v)
		case "rdrs_buffer_pool_events":
			put(m.BufferEvents, l["pool"], l["event"], v)
		case "rdrs_limits":
			if l["name"] == "memory_limit_bytes" {
				m.MemoryLimit = v
			}
		}
	}
	for _, h := range m.Latency {
		sort.Sort(h)
	}
	return m
}

func (m *RESTMetrics) histogram(endpoint string) *Histogram {
	h := m.Latency[endpoint]
	if h == nil {
		h = &Histogram{}
		m.Latency[endpoint] = h
	}
	return h
}

func (h *Histogram) Len() int           { return len(h.Bounds) }
func (h *Histogram) Less(i, j int) bool { return h.Bounds[i] < h.Bounds[j] }
func (h *Histogram) Swap(i, j int) {
	h.Bounds[i], h.Bounds[j] = h.Bounds[j], h.Bounds[i]
	h.Counts[i], h.Counts[j] = h.Counts[j], h.Counts[i]
}

// Quantile interpolates inside the bucket that holds q. NaN without
// observations. A value beyond the last bound gives that bound.
func Quantile(q float64, bounds, cumulative []float64) float64 {
	n := len(cumulative)
	if n == 0 || cumulative[n-1] <= 0 {
		return math.NaN()
	}
	rank := q * cumulative[n-1]
	i := sort.Search(n-1, func(i int) bool { return cumulative[i] >= rank })
	if math.IsInf(bounds[i], 1) {
		if i == 0 {
			return math.NaN()
		}
		return bounds[i-1]
	}
	lower, below := 0.0, 0.0
	if i > 0 {
		lower, below = bounds[i-1], cumulative[i-1]
	}
	if cumulative[i] == below {
		return bounds[i]
	}
	return lower + (bounds[i]-lower)*(rank-below)/(cumulative[i]-below)
}

func put(m map[string]map[string]float64, a, b string, v float64) {
	if m[a] == nil {
		m[a] = map[string]float64{}
	}
	m[a][b] += v
}

func parseSample(line string) (name string, labels map[string]string, v float64, ok bool) {
	if line == "" || line[0] == '#' {
		return
	}
	i := strings.LastIndexByte(line, ' ')
	if i < 0 {
		return
	}
	v, err := strconv.ParseFloat(line[i+1:], 64)
	if err != nil {
		return
	}
	name = line[:i]
	labels = map[string]string{}
	if b := strings.IndexByte(name, '{'); b >= 0 && strings.HasSuffix(name, "}") {
		// No label of the REST server holds a comma or an escaped quote.
		for kv := range strings.SplitSeq(name[b+1:len(name)-1], ",") {
			if k, val, found := strings.Cut(kv, "="); found {
				labels[k] = strings.Trim(val, `"`)
			}
		}
		name = name[:b]
	}
	return name, labels, v, true
}
