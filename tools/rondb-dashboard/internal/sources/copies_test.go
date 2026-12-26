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
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/config"
)

func TestSyncServers(t *testing.T) {
	ready := true
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/readyz" {
			if !ready {
				w.WriteHeader(http.StatusServiceUnavailable)
			}
			fmt.Fprintln(w, "no changes for 12 s")
			return
		}
		fmt.Fprint(w, `# HELP lakesync_ready x
# TYPE lakesync_ready gauge
lakesync_ready 1
lakesync_leading 1
lakesync_subscribed 1
lakesync_epochs_captured_total 77
lakesync_last_captured_gci 5000
lakesync_last_capture_timestamp_seconds 1800000000
lakesync_log_bytes 1024
lakesync_watermark_gci{table="d.t"} 4990
lakesync_rows_committed_total{table="d.t"} 12
lakesync_commit_errors_total{table="d.t"} 2
lakesync_commit_unknown_total{table="d.t"} 1
lakesync_watermark_gci{table="d.a\"} b,c=\\"} 3
`)
	}))
	defer h.Close()
	tier, err := newRESTTier(config.Tier{Addresses: []string{strings.TrimPrefix(h.URL, "http://")}})
	if err != nil {
		t.Fatal(err)
	}
	s := tier.syncServers(context.Background())[0]
	m := s.Metrics
	if s.Error != "" || !m.Ready || !m.Leading || !m.Subscribed || m.CapturedGCI != 5000 || m.CapturedAt.Unix() != 1800000000 || m.LogBytes != 1024 {
		t.Errorf("%+v %+v", s, m)
	}
	if x := m.Tables["d.t"]; x.Watermark != 4990 || x.Rows != 12 || x.Errors != 3 || !x.LastCommit.IsZero() {
		t.Errorf("%+v", x)
	}
	if m.Tables[`d.a"} b,c=\`].Watermark != 3 || len(m.Tables) != 2 {
		t.Errorf("%+v", m.Tables)
	}
	ready = false
	if s = tier.syncServers(context.Background())[0]; s.Metrics.Ready || s.NotReady != "no changes for 12 s" {
		t.Errorf("%+v", s)
	}
}

func TestTTLPages(t *testing.T) {
	const total = 250
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/0.1.0/ttl-purge":
			fmt.Fprint(w, `{"status":{"state":"outside_window","active_window":"22:00-06:00"},"metrics":{"rounds_completed":9}}`)
		case "/0.1.0/ttl-purge/tables":
			offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
			limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
			tables := []map[string]any{}
			for i := offset; i < min(offset+limit, total); i++ {
				tables = append(tables, map[string]any{"database": "d", "table": fmt.Sprint(i), "ttl_sec": 60, "rows_purged": i, "last_purge_time_epoch_ms": 5})
			}
			json.NewEncoder(w).Encode(map[string]any{"total": total, "tables": tables})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer h.Close()
	tier, err := newRESTTier(config.Tier{Addresses: []string{strings.TrimPrefix(h.URL, "http://")}})
	if err != nil {
		t.Fatal(err)
	}
	s := tier.ttl(context.Background())[0]
	if s.Error != "" || s.State != "outside_window" || s.Window != "22:00-06:00" || s.Rounds != 9 || s.More != 0 {
		t.Errorf("%+v", s)
	}
	if len(s.Tables) != total || s.Tables[249].Rows != 249 || s.Tables[0].Last.UnixMilli() != 5 {
		t.Errorf("%d tables", len(s.Tables))
	}
}
