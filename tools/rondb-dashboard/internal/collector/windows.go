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
	"slices"
	"sort"
	"time"
)

const (
	windowsKept = 24 * time.Hour
	// Rows older than fineMinutes are kept by coarse minutes.
	fineMinutes = 75
	coarse      = 15
	// sampleGap is a time without samples that does not count as one moment.
	sampleGap = 2 * time.Minute
)

// windows adds up what the counters of several servers grew by, per key and
// minute. Not safe for concurrent use.
type windows struct {
	since   time.Time // of the first sample, zero before it
	last    time.Time // of the newest
	rows    map[string][]minuteRows
	servers map[string]*serverCounters
	// gapFrom to gapTo is the last time without samples of a server.
	gapFrom, gapTo time.Time
}

type minuteRows struct {
	minute int64 // unix time / 60
	rows   float64
}

type serverCounters struct {
	address string
	alive   float64
	values  map[string]float64
	seen    map[string]time.Time // when values had the key last
	at      time.Time
}

func newWindows() *windows {
	return &windows{rows: map[string][]minuteRows{}, servers: map[string]*serverCounters{}}
}

// observe takes the counters of one server. alive is one that only falls when
// the server starts again. The first values of a server are only the base: they
// can be from long ago. A key that a known server did not have before is new.
func (w *windows) observe(now time.Time, server, address string, alive float64, values map[string]float64) {
	if w.since.IsZero() {
		w.since = now
	}
	w.last = now
	s := w.servers[server]
	if s == nil {
		s = &serverCounters{address: address, alive: alive, values: map[string]float64{}, seen: map[string]time.Time{}}
		w.servers[server] = s
		for k, v := range values {
			s.values[k], s.seen[k] = v, now
		}
		s.at = now
		return
	}
	if s.address != address || alive < s.alive {
		clear(s.values)
	}
	from := s.at
	if now.Sub(from) < sampleGap {
		from = now
	} else {
		w.gapFrom, w.gapTo = from, now
	}
	for k, v := range values {
		d := v
		if last := s.values[k]; v >= last {
			d = v - last
		}
		s.values[k], s.seen[k] = v, now
		if d > 0 {
			w.spread(from, now, k, d)
		}
	}
	s.address, s.alive, s.at = address, alive, now
}

// spread puts the rows evenly over the minutes from from to now.
func (w *windows) spread(from, now time.Time, key string, rows float64) {
	first, last := from.Unix()/60, now.Unix()/60
	if oldest := last - int64(windowsKept/time.Minute); first < oldest {
		first = oldest
	}
	n := max(1, last-first)
	if first == last {
		w.add(last, key, rows)
		return
	}
	for m := first + 1; m <= last; {
		next := m + 1
		if m < last-fineMinutes {
			next = min(m-m%coarse+coarse, last-fineMinutes)
		}
		w.add(m, key, rows*float64(next-m)/float64(n))
		m = next
	}
}

func (w *windows) add(minute int64, key string, rows float64) {
	l := w.rows[key]
	// Another server can have later minutes already.
	i := sort.Search(len(l), func(i int) bool { return l[i].minute >= minute })
	if i < len(l) {
		if l[i].minute == minute {
			l[i].rows += rows
		} else {
			w.rows[key] = slices.Insert(l, i, minuteRows{minute, rows})
		}
		return
	}
	out := l[:0]
	for _, x := range l {
		if x.minute < minute-int64(windowsKept/time.Minute)-coarse {
			continue
		}
		if x.minute < minute-fineMinutes {
			x.minute -= x.minute % coarse
		}
		if n := len(out); n > 0 && out[n-1].minute == x.minute {
			out[n-1].rows += x.rows
			continue
		}
		out = append(out, x)
	}
	w.rows[key] = append(out, minuteRows{minute, rows})
}

// forget drops servers and keys that have nothing left to show.
func (w *windows) forget(now time.Time) {
	for k, s := range w.servers {
		if now.Sub(s.at) > windowsKept {
			delete(w.servers, k)
			continue
		}
		// Not at once: an answer can lack a table.
		for x, at := range s.seen {
			if now.Sub(at) > windowsKept {
				delete(s.seen, x)
				delete(s.values, x)
			}
		}
	}
	for k, l := range w.rows {
		if l[len(l)-1].minute < (now.Unix()/60)-int64(windowsKept/time.Minute) {
			delete(w.rows, k)
		}
	}
}

// gap tells about a time without samples that is still in the windows.
func (w *windows) gap(now time.Time) string {
	if w.gapTo.IsZero() || now.Sub(w.gapTo) > windowsKept {
		return ""
	}
	return "A server gave no numbers from " + w.gapFrom.UTC().Format("15:04") + " to " + w.gapTo.UTC().Format("15:04") +
		" UTC. Its rows are spread evenly over that time."
}

func (w *windows) sum(now time.Time, key string, d time.Duration) float64 {
	from, n := now.Unix()/60-int64(d/time.Minute)+1, 0.0
	if d > fineMinutes*time.Minute {
		from -= from % coarse // rows of that age are stored so
	}
	for _, x := range w.rows[key] {
		if x.minute >= from {
			n += x.rows
		}
	}
	return n
}

// Windows is what was counted in the last 5 minutes, hour and 24 hours.
type Windows struct {
	Minutes5 float64 `json:"minutes5"`
	Hour     float64 `json:"hour"`
	Day      float64 `json:"day"`
}

func (w *windows) of(now time.Time, key string) Windows {
	return Windows{w.sum(now, key, 5*time.Minute), w.sum(now, key, time.Hour), w.sum(now, key, windowsKept)}
}

// series returns the rows per step of the last d, for one key or, if it is
// empty, for all of them. Only steps that were counted from their start to
// their end have a value.
func (w *windows) series(now time.Time, key string, d, step time.Duration) Series {
	out := Series{Times: []int64{}, Values: map[string][]Num{}}
	size := int64(step / time.Minute)
	last := now.Unix()/60/size - 1
	n := int64(d / step)
	first := last - n + 1
	whole := func(step int64) bool {
		return !w.since.IsZero() && step*size*60 >= w.since.Unix() && (step+1)*size*60 <= w.last.Unix()+int64(sampleGap/time.Second)
	}
	values := make([]Num, n)
	for i := range n {
		out.Times = append(out.Times, (first+i)*size*60)
		if !whole(first + i) {
			values[i] = Num(nan)
		}
	}
	add := func(l []minuteRows) {
		for _, x := range l {
			if i := x.minute/size - first; i >= 0 && i < n && whole(x.minute/size) {
				values[i] += Num(x.rows)
			}
		}
	}
	if key != "" {
		add(w.rows[key])
	} else {
		for _, l := range w.rows {
			add(l)
		}
	}
	if whole(last) {
		out.Values["rows"] = values
	}
	return out
}
