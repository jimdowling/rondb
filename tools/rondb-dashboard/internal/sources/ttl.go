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
	"strconv"
	"time"
)

// TTLServer is the TTL purge worker of one REST server. The servers share the
// partitions of a table.
type TTLServer struct {
	Server
	// State is running, paused (no table has a TTL), outside_window, disabled,
	// stopped or error.
	State string
	// Window is the time of the day in UTC in which it removes rows, as
	// HH:MM-HH:MM. Empty means always.
	Window string
	// Rounds only grows while the server runs.
	Rounds float64
	Tables []TTLTable
	// More is the number of tables that were not read.
	More int
}

type TTLTable struct {
	Database, Table string
	TTLSeconds      float64
	// Rows were removed since the start of the server.
	Rows float64
	Last time.Time // zero when it never looked at the table
}

const (
	ttlPage   = 100 // the most that the server returns
	ttlTables = 20000
)

func (l *Live) TTL(ctx context.Context) []TTLServer { return l.rest.ttl(ctx) }

func (t *restTier) ttl(ctx context.Context) []TTLServer {
	eps := t.resolver.endpoints(ctx)
	out := make([]TTLServer, len(eps))
	parallel(len(eps), func(i int) {
		s := TTLServer{Server: Server{Name: eps[i].name, Address: eps[i].addr, Error: eps[i].err}}
		if s.Error == "" {
			if err := t.ttlServer(ctx, eps[i].addr, &s); err != nil {
				s.Error = message(err)
			}
			s.At = time.Now()
		}
		out[i] = s
	})
	return out
}

func (t *restTier) ttlServer(ctx context.Context, addr string, s *TTLServer) error {
	read := func(path string, v any) error {
		code, b, err := t.get(ctx, addr, path)
		if err != nil {
			return err
		}
		if code != http.StatusOK {
			return fmt.Errorf("ttl-purge answers with status %d", code)
		}
		return json.Unmarshal(b, v)
	}
	var all struct {
		Status struct {
			State  string `json:"state"`
			Window string `json:"active_window"`
		} `json:"status"`
		Metrics struct {
			Rounds float64 `json:"rounds_completed"`
		} `json:"metrics"`
	}
	if err := read("/0.1.0/ttl-purge", &all); err != nil {
		return err
	}
	s.State, s.Window, s.Rounds = all.Status.State, all.Status.Window, all.Metrics.Rounds
	// The pages are cut from a list in the order of the names, so a table that
	// is created or dropped meanwhile can repeat or hide another one.
	seen := map[[2]string]bool{}
	for offset := 0; offset < ttlTables; offset += ttlPage {
		var page struct {
			Total  int `json:"total"`
			Tables []struct {
				Database string  `json:"database"`
				Table    string  `json:"table"`
				TTL      float64 `json:"ttl_sec"`
				Rows     float64 `json:"rows_purged"`
				Last     int64   `json:"last_purge_time_epoch_ms"`
			} `json:"tables"`
		}
		if err := read("/0.1.0/ttl-purge/tables?limit="+strconv.Itoa(ttlPage)+"&offset="+strconv.Itoa(offset), &page); err != nil {
			return err
		}
		for _, x := range page.Tables {
			if k := [2]string{x.Database, x.Table}; !seen[k] {
				seen[k] = true
				v := TTLTable{Database: x.Database, Table: x.Table, TTLSeconds: x.TTL, Rows: x.Rows}
				if x.Last > 0 {
					v.Last = time.UnixMilli(x.Last)
				}
				s.Tables = append(s.Tables, v)
			}
		}
		s.More = max(0, page.Total-offset-ttlPage)
		if s.More == 0 || len(page.Tables) == 0 {
			break
		}
	}
	return nil
}
