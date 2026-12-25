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
	"log/slog"
	"math"
	"strconv"
	"time"
)

const (
	historyTicks = 360 // 1 h of 10 s samples
	// MaxSeries times historyTicks times 4 bytes is the limit of the history: 11.5 MB.
	MaxSeries = 8000
)

// History keeps the last samples of named series on one time axis. A sample
// without a value for a series is a gap. Not safe for concurrent use.
type History struct {
	times  []int64 // unix milliseconds, a ring
	series map[string][]float32
	next   int
	count  int
	full   bool // MaxSeries was reached, logged once
}

func NewHistory() *History {
	return &History{times: make([]int64, historyTicks), series: map[string][]float32{}}
}

var nan32 = float32(math.NaN())

func (h *History) Append(t time.Time, values map[string]float64) {
	h.times[h.next] = t.UnixMilli()
	for k, s := range h.series {
		if v, ok := values[k]; ok {
			s[h.next] = float32(v)
		} else {
			s[h.next] = nan32
		}
	}
	for k, v := range values {
		if _, ok := h.series[k]; ok {
			continue
		}
		if len(h.series) >= MaxSeries {
			if !h.full {
				h.full = true
				slog.Warn("history is full, further series are not kept", "limit", MaxSeries)
			}
			break
		}
		s := make([]float32, historyTicks)
		for i := range s {
			s[i] = nan32
		}
		s[h.next] = float32(v)
		h.series[k] = s
	}
	h.next = (h.next + 1) % historyTicks
	h.count = min(h.count+1, historyTicks)
	if h.next == 0 {
		h.prune()
	}
}

func (h *History) prune() {
	for k, s := range h.series {
		empty := true
		for _, v := range s {
			if v == v {
				empty = false
				break
			}
		}
		if empty {
			delete(h.series, k)
		}
	}
}

// Num is a float that is null in JSON when there is no value.
type Num float64

func (n Num) MarshalJSON() ([]byte, error) {
	f := float64(n)
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return []byte("null"), nil
	}
	return strconv.AppendFloat(nil, f, 'g', 6, 64), nil
}

// Series is a part of the history. Times are in unix seconds.
type Series struct {
	Times  []int64          `json:"times"`
	Values map[string][]Num `json:"values"`
}

// Window returns the named series of the last d. pick maps the name of a
// series to the name in the result, or to "" to leave it out.
func (h *History) Window(d time.Duration, now time.Time, pick func(string) string) Series {
	from := now.Add(-d).UnixMilli()
	idx := make([]int, 0, h.count)
	out := Series{Times: []int64{}, Values: map[string][]Num{}}
	for i := range h.count {
		j := (h.next - h.count + i + historyTicks) % historyTicks
		if h.times[j] >= from {
			idx = append(idx, j)
			out.Times = append(out.Times, h.times[j]/1000)
		}
	}
	for k, s := range h.series {
		name := pick(k)
		if name == "" {
			continue
		}
		v := make([]Num, len(idx))
		for i, j := range idx {
			v[i] = Num(s[j])
		}
		out.Values[name] = v
	}
	return out
}
