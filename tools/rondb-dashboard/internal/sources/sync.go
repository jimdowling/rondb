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
	"fmt"
	"net/http"
	"strings"
	"time"
)

// SyncServer is one replica of lakeSync, which copies the changes of tables to
// Apache Iceberg.
type SyncServer struct {
	Server
	Metrics *SyncMetrics // nil when it did not answer
	// NotReady is what a replica that is not ready says about it.
	NotReady string
}

// SyncMetrics is what the dashboard uses of /metrics. Counters count since the
// start of the replica.
type SyncMetrics struct {
	Epochs float64
	// CapturedGCI is the newest global checkpoint received, at CapturedAt.
	CapturedGCI float64
	CapturedAt  time.Time
	Subscribed  bool
	Ready       bool
	// Leading is set on the replica that commits.
	Leading  bool
	LogBytes float64
	Tables   map[string]SyncTable // by database.table
}

type SyncTable struct {
	// Watermark: every change up to this global checkpoint is in the Iceberg
	// table. 0 before the first load.
	Watermark float64
	Rows      float64
	Commits   float64
	// Errors are commits that failed or whose outcome is not known.
	Errors float64
	// Gaps counts the ranges of changes that no replica captured, and the
	// first load.
	Gaps       float64
	AsNull     float64 // values that the Iceberg type cannot hold
	LastCommit time.Time
}

func (l *Live) Sync(ctx context.Context) []SyncServer { return l.sync.syncServers(ctx) }

func (t *restTier) syncServers(ctx context.Context) []SyncServer {
	eps := t.resolver.endpoints(ctx)
	out := make([]SyncServer, len(eps))
	parallel(len(eps), func(i int) {
		s := SyncServer{Server: Server{Name: eps[i].name, Address: eps[i].addr, Error: eps[i].err}}
		defer func() { out[i] = s }()
		if s.Error != "" {
			return
		}
		code, b, err := t.get(ctx, eps[i].addr, "/metrics")
		if err == nil && code != http.StatusOK {
			err = fmt.Errorf("/metrics answers with status %d", code)
		}
		if err != nil {
			s.Error = message(err)
			return
		}
		s.Metrics, s.At = ParseSyncMetrics(string(b)), time.Now()
		// lakesync_ready stays 1 for a while when no changes arrive any more.
		if code, b, err := t.get(ctx, eps[i].addr, "/readyz"); err == nil && code != http.StatusOK {
			s.Metrics.Ready, s.NotReady = false, strings.TrimSpace(string(b))
		}
	})
	return out
}

// ParseSyncMetrics reads the Prometheus text format of lakeSync.
func ParseSyncMetrics(text string) *SyncMetrics {
	m := &SyncMetrics{Tables: map[string]SyncTable{}}
	unix := func(v float64) time.Time {
		if v <= 0 {
			return time.Time{}
		}
		return time.Unix(int64(v), 0)
	}
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		// The name of a table can hold what separates labels.
		if name, rest, ok := strings.Cut(line, `{table="`); ok {
			end := strings.LastIndex(rest, `"} `)
			if end < 0 {
				continue
			}
			_, _, v, ok := parseSample("x " + rest[end+3:])
			if !ok {
				continue
			}
			key := strings.NewReplacer(`\\`, `\`, `\"`, `"`).Replace(rest[:end])
			x := m.Tables[key]
			switch name {
			case "lakesync_watermark_gci":
				x.Watermark = v
			case "lakesync_rows_committed_total":
				x.Rows = v
			case "lakesync_commits_total":
				x.Commits = v
			case "lakesync_commit_errors_total", "lakesync_commit_unknown_total":
				x.Errors += v
			case "lakesync_gaps_total":
				x.Gaps = v
			case "lakesync_unrepresentable_values_total":
				x.AsNull = v
			case "lakesync_last_commit_timestamp_seconds":
				x.LastCommit = unix(v)
			}
			m.Tables[key] = x
			continue
		}
		name, _, v, ok := parseSample(line)
		if !ok {
			continue
		}
		switch name {
		case "lakesync_epochs_captured_total":
			m.Epochs = v
		case "lakesync_last_captured_gci":
			m.CapturedGCI = v
		case "lakesync_last_capture_timestamp_seconds":
			m.CapturedAt = unix(v)
		case "lakesync_subscribed":
			m.Subscribed = v == 1
		case "lakesync_ready":
			m.Ready = v == 1
		case "lakesync_leading":
			m.Leading = v == 1
		case "lakesync_log_bytes":
			m.LogBytes = v
		}
	}
	return m
}
