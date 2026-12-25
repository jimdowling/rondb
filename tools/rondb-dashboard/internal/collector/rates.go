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

import "time"

// rates turns counters into rates per second.
type rates struct {
	prev map[string]reading
}

type reading struct {
	value float64
	epoch int64
	at    time.Time
}

func newRates() *rates { return &rates{prev: map[string]reading{}} }

// delta returns the increase since the last call for key and the time that
// passed. ok is false for the first value, and when the counter started again:
// its epoch changed or it fell. That is a gap, not a rate.
func (r *rates) delta(key string, value float64, epoch int64, at time.Time) (d, seconds float64, ok bool) {
	p, seen := r.prev[key]
	r.prev[key] = reading{value, epoch, at}
	seconds = at.Sub(p.at).Seconds()
	if !seen || p.epoch != epoch || value < p.value || seconds <= 0 {
		return 0, 0, false
	}
	return value - p.value, seconds, true
}

func (r *rates) rate(key string, value float64, epoch int64, at time.Time) (float64, bool) {
	d, s, ok := r.delta(key, value, epoch, at)
	if !ok {
		return 0, false
	}
	return d / s, true
}

// forget drops counters that were not read for d.
func (r *rates) forget(now time.Time, d time.Duration) {
	for k, p := range r.prev {
		if now.Sub(p.at) > d {
			delete(r.prev, k)
		}
	}
}
