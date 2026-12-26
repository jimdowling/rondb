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
	"net/http"
	"strings"
	"time"

	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/collector"
)

type syncServer struct {
	Name     string        `json:"name"`
	State    string        `json:"state"`
	Detail   string        `json:"detail"`
	Capture  *time.Time    `json:"capture"`
	LogBytes collector.Num `json:"logBytes"`
	Tables   int           `json:"tables"`
}

func (s *Server) sync(r *http.Request) (any, error) {
	st, err := s.state()
	if err != nil {
		return nil, err
	}
	d, err := minutes(r, 60, 60)
	if err != nil {
		return nil, err
	}
	if !st.Topology.LakeSync.Configured {
		return nil, badRequest("the dashboard is not connected to lakeSync")
	}
	out := struct {
		page
		Servers []syncServer          `json:"servers"`
		Tables  []collector.SyncTable `json:"tables"`
		Late    float64               `json:"late"` // seconds
		// Since is when the rows began to be counted.
		Since  *time.Time       `json:"since"`
		Series collector.Series `json:"series"`
	}{page: newPage(st), Servers: []syncServer{}, Tables: []collector.SyncTable{}, Late: s.collector.LateAfter().Seconds(), Since: st.SyncSince}
	for i, t := range st.Topology.LakeSync.Servers {
		v := syncServer{Name: t.Name, State: t.State, Detail: t.Detail, LogBytes: collector.Num(nan)}
		if m := (*st.LakeSync.Data)[i].Metrics; m != nil {
			v.LogBytes, v.Tables = collector.Num(m.LogBytes), len(m.Tables)
			if !m.CapturedAt.IsZero() {
				v.Capture = &m.CapturedAt
			}
		}
		out.Servers = append(out.Servers, v)
	}
	if st.Sync != nil {
		out.Tables = st.Sync
	}
	if !st.SyncAt.Equal(st.At) {
		note := "No lakeSync server answers."
		if !st.SyncAt.IsZero() {
			note += " The last answer was at " + st.SyncAt.UTC().Format("15:04:05") + " UTC. How far the tables are behind is not known."
		}
		out.Notes = append(out.Notes, note)
	}
	if st.SyncGap != "" {
		out.Notes = append(out.Notes, st.SyncGap)
	}
	out.Series = s.collector.Window(d, func(k string) string {
		v, _ := strings.CutPrefix(k, "sync.")
		if v == k {
			return ""
		}
		return v
	})
	return out, nil
}

// steps of the chart of removed rows, by window in minutes.
var ttlSteps = map[string][2]time.Duration{
	"":     {time.Hour, time.Minute},
	"60":   {time.Hour, time.Minute},
	"1440": {24 * time.Hour, 15 * time.Minute},
}

func (s *Server) ttl(r *http.Request) (any, error) {
	st, err := s.state()
	if err != nil {
		return nil, err
	}
	q := r.URL.Query()
	w, ok := ttlSteps[q.Get("minutes")]
	if !ok {
		return nil, badRequest("minutes must be 60 or 1440")
	}
	database, table := q.Get("database"), q.Get("table")
	if (database == "") != (table == "") {
		return nil, badRequest("database and table belong together")
	}
	if !st.Topology.REST.Configured {
		return nil, badRequest("the dashboard is not connected to REST servers, which remove expired rows")
	}
	t := s.collector.TTL(database, table, w[0], w[1])
	if t.At.IsZero() {
		return nil, errNoSample
	}
	p := newPage(st)
	p.Notes = append(p.Notes, t.Notes...)
	out := struct {
		page
		Read    time.Time             `json:"read"`
		Since   *time.Time            `json:"since"`
		Step    float64               `json:"step"` // seconds
		Servers []collector.TTLServer `json:"servers"`
		Tables  []collector.TTLTable  `json:"tables"`
		Removed collector.Windows     `json:"removed"`
		Table   string                `json:"table"` // of the series, empty for all
		Series  collector.Series      `json:"series"`
	}{p, t.At, nil, w[1].Seconds(), t.Servers, t.Tables, t.Removed, strings.Trim(database+"."+table, "."), t.Series}
	if !t.Since.IsZero() {
		out.Since = &t.Since
	}
	return out, nil
}
