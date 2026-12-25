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
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/config"
)

const resolveEvery = 30 * time.Second

type endpoint struct {
	name string
	addr string // ip:port; empty when the name is gone from DNS
	err  string
}

// resolver turns the addresses of a tier into its servers. It remembers the
// servers it has seen: one that disappears from DNS stays in the list as
// missing while fewer than expected are left.
type resolver struct {
	tier       config.Tier
	lookupHost func(context.Context, string) ([]string, error)
	lookupAddr func(context.Context, string) ([]string, error)

	mu    sync.Mutex
	last  time.Time
	known map[string]endpoint
	// shared are the addresses that stand for several servers.
	shared map[string]bool
}

func newResolver(t config.Tier) *resolver {
	return &resolver{tier: t, known: map[string]endpoint{}, shared: map[string]bool{},
		lookupHost: net.DefaultResolver.LookupHost, lookupAddr: net.DefaultResolver.LookupAddr}
}

func (r *resolver) endpoints(ctx context.Context) []endpoint {
	r.mu.Lock()
	defer r.mu.Unlock()
	if time.Since(r.last) >= resolveEvery || len(r.known) < r.tier.Expected {
		r.refresh(ctx)
		r.last = time.Now()
	}
	out := make([]endpoint, 0, len(r.known))
	for _, e := range r.known {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out
}

func (r *resolver) refresh(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var list []endpoint
	for _, a := range r.tier.Addresses {
		host, port, err := net.SplitHostPort(a)
		if err != nil {
			continue
		}
		ips, err := r.lookupHost(ctx, host)
		if err != nil {
			// One address per server: the name itself is the missing server.
			if len(r.tier.Addresses) > 1 || r.tier.Expected == 1 && !r.shared[a] {
				list = append(list, endpoint{name: shortName(host), err: "the name " + host + " does not resolve"})
			}
			continue
		}
		// Once a name had several servers its servers keep their own names,
		// also when one is left: the names identify them over time.
		r.shared[a] = r.shared[a] || len(ips) > 1 || r.tier.Expected > len(r.tier.Addresses)
		for _, ip := range ips {
			n := shortName(host)
			if r.shared[a] {
				n = r.reverse(ctx, ip)
			}
			list = append(list, endpoint{name: n, addr: net.JoinHostPort(ip, port)})
		}
	}
	addrs := map[string]map[string]bool{}
	for _, e := range list {
		if addrs[e.name] == nil {
			addrs[e.name] = map[string]bool{}
		}
		addrs[e.name][e.addr] = true
	}
	found := map[string]endpoint{}
	for _, e := range list {
		if len(addrs[e.name]) > 1 && e.addr != "" {
			e.name = e.addr
		}
		found[e.name] = e
	}
	missing := make([]string, 0)
	for n := range r.known {
		if _, ok := found[n]; !ok {
			missing = append(missing, n)
		}
	}
	sort.Strings(missing)
	for _, n := range missing {
		if len(found) >= r.tier.Expected {
			break
		}
		found[n] = endpoint{name: n, err: "gone from DNS"}
	}
	r.known = found
}

func (r *resolver) reverse(ctx context.Context, ip string) string {
	if names, err := r.lookupAddr(ctx, ip); err == nil && len(names) > 0 {
		sort.Strings(names)
		return shortName(names[0])
	}
	return ip
}

// shortName is the first label of a host name, or the address itself.
func shortName(host string) string {
	if net.ParseIP(host) != nil {
		return host
	}
	n, _, _ := strings.Cut(host, ".")
	return n
}
