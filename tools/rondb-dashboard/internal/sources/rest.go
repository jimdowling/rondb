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
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/config"
)

const maxReply = 8 << 20

type restTier struct {
	resolver *resolver
	client   *http.Client
	scheme   string
	host     string // sent as Host; the connection goes to the address
}

func newRESTTier(t config.Tier) (*restTier, error) {
	r := &restTier{resolver: newResolver(t), scheme: "http", host: t.TLS.ServerName}
	tr := &http.Transport{MaxIdleConnsPerHost: 1, IdleConnTimeout: time.Minute}
	if t.TLS.Enabled {
		c, err := clientTLS(t.TLS)
		if err != nil {
			return nil, err
		}
		r.scheme, tr.TLSClientConfig = "https", c
	}
	r.client = &http.Client{
		Transport:     tr,
		Timeout:       5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return r, nil
}

func (t *restTier) get(ctx context.Context, addr, path string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.scheme+"://"+addr+path, nil)
	if err != nil {
		return 0, nil, err
	}
	if t.host != "" {
		req.Host = t.host
	}
	resp, err := t.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxReply))
	return resp.StatusCode, b, err
}

func (t *restTier) servers(ctx context.Context) []RESTServer {
	eps := t.resolver.endpoints(ctx)
	out := make([]RESTServer, len(eps))
	parallel(len(eps), func(i int) {
		s := RESTServer{Server: Server{Name: eps[i].name, Address: eps[i].addr, Error: eps[i].err}}
		defer func() { out[i] = s }()
		if s.Error != "" {
			return
		}
		// Not the connection gauge of the metrics: that one can stay
		// "connected" with all data nodes down.
		code, _, err := t.get(ctx, eps[i].addr, "/0.1.0/health")
		if err != nil {
			s.Error = message(err)
			return
		}
		s.Healthy = code == http.StatusOK
		code, b, err := t.get(ctx, eps[i].addr, "/metrics")
		switch {
		case err != nil:
			s.MetricsError = message(err)
		case code != http.StatusOK:
			s.MetricsError = fmt.Sprintf("/metrics answers with status %d", code)
		default:
			s.Metrics, s.At = ParseRESTMetrics(string(b)), time.Now()
		}
	})
	return out
}

func (t *restTier) slowScans(ctx context.Context) []ServerSlowScans {
	eps := t.resolver.endpoints(ctx)
	out := make([]ServerSlowScans, len(eps))
	parallel(len(eps), func(i int) {
		s := ServerSlowScans{Server: Server{Name: eps[i].name, Address: eps[i].addr, Error: eps[i].err}}
		defer func() { out[i] = s }()
		if s.Error != "" {
			return
		}
		code, b, err := t.get(ctx, eps[i].addr, "/0.1.0/slow-scans")
		if err != nil {
			s.Error = message(err)
			return
		}
		if code != http.StatusOK {
			s.Error = fmt.Sprintf("slow-scans answers with status %d", code)
			return
		}
		if err := parseSlowScans(b, &s); err != nil {
			s.Error = err.Error()
		}
	})
	return out
}

func parseSlowScans(b []byte, s *ServerSlowScans) error {
	var r struct {
		Enabled     bool    `json:"enabled"`
		ThresholdUs float64 `json:"threshold_us"`
		TotalCount  float64 `json:"total_count"`
		SlowScans   []struct {
			TimestampMs int64              `json:"timestamp_ms"`
			TotalUs     float64            `json:"total_us"`
			Timings     map[string]float64 `json:"timings"`
			Context     struct {
				Database  string  `json:"database"`
				Table     string  `json:"table"`
				IndexName string  `json:"index_name"`
				Rows      float64 `json:"rows_fetched"`
				Limit     float64 `json:"limit"`
				HasFilter bool    `json:"has_filter"`
			} `json:"context"`
		} `json:"slow_scans"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return fmt.Errorf("slow-scans: %w", err)
	}
	s.Enabled, s.ThresholdUs, s.Total = r.Enabled, r.ThresholdUs, r.TotalCount
	for _, x := range r.SlowScans {
		t := map[string]float64{}
		for k, v := range x.Timings {
			t[strings.TrimSuffix(k, "_us")] = v
		}
		s.Scans = append(s.Scans, SlowScan{Time: time.UnixMilli(x.TimestampMs).UTC(), TotalUs: x.TotalUs, Timings: t,
			Database: x.Context.Database, Table: x.Context.Table, Index: x.Context.IndexName,
			Rows: x.Context.Rows, Limit: x.Context.Limit, HasFilter: x.Context.HasFilter})
	}
	return nil
}
