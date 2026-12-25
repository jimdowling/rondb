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
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/config"
)

func TestQuantile(t *testing.T) {
	inf := math.Inf(1)
	bounds := []float64{1, 2, 4, inf}
	for _, tc := range []struct {
		q    float64
		c    []float64
		want float64
	}{
		{.5, []float64{10, 20, 20, 20}, 1},
		{.75, []float64{10, 20, 20, 20}, 1.5},
		{.5, []float64{0, 0, 10, 10}, 3},
		{.99, []float64{0, 0, 0, 10}, 4}, // beyond the last bound
		{.5, []float64{0, 0, 0, 0}, math.NaN()},
	} {
		got := Quantile(tc.q, bounds, tc.c)
		if got != tc.want && !(math.IsNaN(got) && math.IsNaN(tc.want)) {
			t.Errorf("Quantile(%v, %v) = %v, want %v", tc.q, tc.c, got, tc.want)
		}
	}
	if !math.IsNaN(Quantile(.5, []float64{inf}, []float64{5})) {
		t.Error("a histogram without bounds has no quantile")
	}
}

func TestParseRESTMetrics(t *testing.T) {
	m := ParseRESTMetrics(`# HELP x y
rdrs_endpoints_response_status_count{api_type="REST",endpoint="batch",method="POST",status="200"} 7
rdrs_endpoints_response_status_count{api_type="REST",endpoint="batch",method="POST",status="500"} 2
rdrs_endpoints_response_status_count{api_type="NDB",caused_by_endpoint="batch",endpoint="key"} 900
rdrs_rondb_connection_state 0
rdrs_buffer_pool{pool="request",state="in_use"} 3
rdrs_limits{name="memory_limit_bytes"} 2147483648
http_request_duration_seconds_bucket{api_type="REST",endpoint="batch",method="POST",le="+Inf"} 7
http_request_duration_seconds_bucket{api_type="REST",endpoint="batch",method="POST",le="8.000000000000001e-05"} 5
http_request_duration_seconds_sum{api_type="REST",endpoint="batch",method="POST"} 0.5
garbage
`)
	if m.Responses["batch"]["200"] != 7 || m.Responses["batch"]["500"] != 2 {
		t.Errorf("responses %v", m.Responses)
	}
	if _, ok := m.Responses["key"]; ok {
		t.Error("keys are counted as requests")
	}
	h := m.Latency["batch"]
	if h.Counts[0] != 5 || !math.IsInf(h.Bounds[1], 1) || h.Sum != .5 {
		t.Errorf("histogram %+v", h)
	}
	if !m.NDBConnected || m.Buffers["request"]["in_use"] != 3 || m.MemoryLimit != 1<<31 {
		t.Errorf("%+v", m)
	}
}

func TestParseSlowScans(t *testing.T) {
	var s ServerSlowScans
	err := parseSlowScans([]byte(`{"slow_scans":[{"timestamp_ms":1700000000000,"thread_id":1,"total_us":20,
		"timings":{"execute_us":12},"context":{"database":"d","table":"t","index_name":"i","rows_fetched":3,"limit":5,
		"has_filter":true,"is_index_scan":true}}],"count":1,"total_count":9,"threshold_us":10,"enabled":true}`), &s)
	if err != nil || !s.Enabled || s.Total != 9 || len(s.Scans) != 1 || s.Scans[0].Timings["execute"] != 12 || s.Scans[0].Table != "t" {
		t.Errorf("%v %+v", err, s)
	}
	if parseSlowScans([]byte("<html>"), &s) == nil {
		t.Error("no error for a reply that is not JSON")
	}
}

type dns map[string][]string

func (d dns) lookup(_ context.Context, name string) ([]string, error) {
	if v := d[name]; len(v) > 0 {
		return v, nil
	}
	return nil, errors.New("no such host")
}

func resolve(r *resolver) string {
	r.last = time.Time{}
	var out []string
	for _, e := range r.endpoints(context.Background()) {
		out = append(out, e.name+"="+e.addr)
	}
	return strings.Join(out, " ")
}

func TestResolver(t *testing.T) {
	names := dns{"db.svc": {"10.0.0.1", "10.0.0.2"}, "10.0.0.1": {"db-0.db.svc."}, "10.0.0.2": {"db-1.db.svc."}, "10.0.0.9": {"db-1.db.svc."}}
	r := newResolver(config.Tier{Addresses: []string{"db.svc:3306"}, Expected: 2})
	r.lookupHost, r.lookupAddr = names.lookup, names.lookup
	steps := []struct {
		addrs []string
		want  string
	}{
		{[]string{"10.0.0.1", "10.0.0.2"}, "db-0=10.0.0.1:3306 db-1=10.0.0.2:3306"},
		{[]string{"10.0.0.1"}, "db-0=10.0.0.1:3306 db-1="},
		{nil, "db-0= db-1="},
		{[]string{"10.0.0.1", "10.0.0.9"}, "db-0=10.0.0.1:3306 db-1=10.0.0.9:3306"}, // a new address, the same server
	}
	for i, s := range steps {
		names["db.svc"] = s.addrs
		if got := resolve(r); got != s.want {
			t.Errorf("step %d: %q, want %q", i, got, s.want)
		}
	}
}

func TestResolverForgetsServersThatWereScaledAway(t *testing.T) {
	names := dns{"db": {"10.0.0.1", "10.0.0.2", "10.0.0.3"}}
	r := newResolver(config.Tier{Addresses: []string{"db:1"}, Expected: 2})
	r.lookupHost, r.lookupAddr = names.lookup, names.lookup
	resolve(r)
	names["db"] = []string{"10.0.0.1", "10.0.0.2"}
	if got := resolve(r); got != "10.0.0.1=10.0.0.1:1 10.0.0.2=10.0.0.2:1" {
		t.Error(got)
	}
}

func TestResolverNamedServers(t *testing.T) {
	r := newResolver(config.Tier{Addresses: []string{"m-0.svc:1186", "m-1.svc:1186"}, Expected: 2})
	names := dns{"m-0.svc": {"10.0.0.1"}}
	r.lookupHost, r.lookupAddr = names.lookup, names.lookup
	if got := resolve(r); got != "m-0=10.0.0.1:1186 m-1=" {
		t.Error(got)
	}
}

func TestResolverKeepsServersApart(t *testing.T) {
	names := dns{"db.svc": {"10.0.0.1", "10.0.0.2"}, "10.0.0.1": {"db-0.db.svc."}, "10.0.0.2": {"db-1.db.svc."}}
	r := newResolver(config.Tier{Addresses: []string{"db.svc:3306"}, Expected: 1})
	r.lookupHost, r.lookupAddr = names.lookup, names.lookup
	resolve(r)
	names["db.svc"] = []string{"10.0.0.2"}
	if got := resolve(r); got != "db-1=10.0.0.2:3306" {
		t.Errorf("after scaling down: %q", got)
	}

	r = newResolver(config.Tier{Addresses: []string{"h.net:3306", "h.net:3307"}, Expected: 2})
	names = dns{"h.net": {"10.0.0.1"}}
	r.lookupHost, r.lookupAddr = names.lookup, names.lookup
	if got := resolve(r); got != "10.0.0.1:3306=10.0.0.1:3306 10.0.0.1:3307=10.0.0.1:3307" {
		t.Errorf("two servers on one host: %q", got)
	}
}

func TestNotConnected(t *testing.T) {
	for msg, want := range map[string]bool{
		"Got error 157 'Connection to NDB failed' from NDBINFO": true,
		"Got error 1570 'x' from NDBINFO":                       false,
	} {
		if got := notConnected(&mysql.MySQLError{Number: 1296, Message: msg}); got != want {
			t.Errorf("%s: %v", msg, got)
		}
	}
}
