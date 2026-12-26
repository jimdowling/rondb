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
	"net"
	"net/url"
	"sort"
	"strings"

	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/config"
	"github.com/logicalclocks/rondb/tools/rondb-dashboard/internal/sources"
)

// States of a server or node.
const (
	Up       = "up"
	Starting = "starting"
	Stopping = "stopping"
	Down     = "down"
	Unused   = "unused" // a configured data node slot that is not meant to run
	Unknown  = "unknown"
)

type Topology struct {
	NodeGroups []NodeGroup `json:"nodeGroups"`
	// ReplicasExpected is per node group.
	ReplicasExpected int `json:"replicasExpected"`

	Management Tier `json:"management"`
	MySQL      Tier `json:"mysql"`
	REST       Tier `json:"rest"`
	LakeSync   Tier `json:"lakeSync"`
	// Others are connected clients that belong to no configured server.
	Others []Client `json:"others"`

	Links []Link `json:"links"`
	// Arbitrator is the node id of the arbitrator, 0 when there is none.
	Arbitrator        int  `json:"arbitrator"`
	ArbitratorKnown   bool `json:"arbitratorKnown"`
	ArbitratorRunning bool `json:"arbitratorRunning"`
}

type NodeGroup struct {
	ID       int        `json:"id"`
	Expected int        `json:"expected"`
	Started  int        `json:"started"`
	Nodes    []DataNode `json:"nodes"`
}

type DataNode struct {
	ID         int    `json:"id"`
	Name       string `json:"name"`
	State      string `json:"state"`
	Phase      int    `json:"phase"`
	Version    string `json:"version"`
	Address    string `json:"address"`
	Uptime     int64  `json:"uptime"`
	President  bool   `json:"president"`
	group      int
	groupKnown bool
}

type Tier struct {
	// Configured is false when the dashboard was given no address for it.
	Configured bool         `json:"configured"`
	Expected   int          `json:"expected"`
	Ready      int          `json:"ready"`
	Servers    []TierServer `json:"servers"`
	Stale      bool         `json:"stale"`
}

type TierServer struct {
	Name    string `json:"name"`
	Address string `json:"address"`
	State   string `json:"state"`
	Detail  string `json:"detail,omitempty"`
	Version string `json:"version"`
	Uptime  int64  `json:"uptime"`
	NodeIDs []int  `json:"nodeIds"`
}

type Client struct {
	Process string `json:"process"`
	Host    string `json:"host"`
	Version string `json:"version"`
	NodeIDs []int  `json:"nodeIds"`
}

// Link is between two data nodes, or between a data node and a management server.
type Link struct {
	From       int    `json:"from"`
	To         int    `json:"to"`
	State      string `json:"state"`
	Overloaded bool   `json:"overloaded"`
	Encrypted  bool   `json:"encrypted"`
	Reconnects int64  `json:"reconnects"`
	SendRate   Num    `json:"sendRate"`
}

// buildTopology merges what the sources say. groups remembers the node group
// of nodes seen running, since a stopped node does not report its own.
func buildTopology(c *config.Config, s *State, groups map[int]int) Topology {
	t := Topology{ReplicasExpected: c.DataNodes.ActiveReplicas, Others: []Client{}, Links: []Link{}}
	ndb := s.NDB.fresh()
	mgmNodes := map[int]mgmNode{}
	if m := s.Management.fresh(); m != nil {
		mgmNodes = managementView(*m)
	}
	t.NodeGroups = nodeGroups(c, ndb, mgmNodes, s.Management.At.After(s.NDB.At), groups)

	ids := map[string][]int{} // by IP address
	ports := map[int]string{}
	version := map[int]string{}
	hosts := map[int]string{}
	if ndb != nil {
		for _, n := range ndb.ConfigNodes {
			hosts[n.NodeID] = n.Hostname
		}
		for _, p := range ndb.Processes {
			version[p.NodeID] = strings.TrimPrefix(p.Version, "RonDB-")
			ids[uriHost(p.URI)] = append(ids[uriHost(p.URI)], p.NodeID)
			ports[p.NodeID] = uriPort(p.URI)
		}
		for _, m := range ndb.Membership {
			t.ArbitratorKnown = true
			t.Arbitrator = m.Arbitrator
			t.ArbitratorRunning = m.ArbState == "ARBIT_RUN" && m.ArbConnected
			if !t.ArbitratorRunning {
				break
			}
		}
	}
	claimed := map[int]bool{}
	// Servers that share a host are told apart by the port they publish.
	claim := func(address string, shared bool, types ...string) []int {
		host, port, _ := net.SplitHostPort(address)
		out := []int{}
		for _, id := range ids[host] {
			if p := process(ndb, id); p != nil && contains(types, p.Name) && !claimed[id] && (!shared || ports[id] == port) {
				claimed[id] = true
				out = append(out, id)
			}
		}
		sort.Ints(out)
		return out
	}

	t.Management = tier(c.Management)
	if m := s.Management.latest(); m != nil {
		t.Management.Stale = s.Management.fresh() == nil
		for _, v := range *m {
			ts := TierServer{Name: v.Name, Address: v.Address, State: Up, Detail: v.Error}
			switch {
			case v.Starting:
				ts.State = Starting
			case v.NeedsTLS:
				// It runs; the cluster state comes from ndbinfo instead.
				ts.State, ts.Detail = Up, "requires TLS, its state is not read"
			case v.Error != "":
				ts.State = Down
			}
			ts.NodeIDs = claim(v.Address, false, "ndb_mgmd")
			if len(ts.NodeIDs) == 0 {
				host, _, _ := net.SplitHostPort(v.Address)
				for id, n := range mgmNodes {
					if n.Type == "MGM" && n.Address == host && host != "" {
						ts.NodeIDs = append(ts.NodeIDs, id)
						ts.Version = n.Version
					}
				}
			}
			t.Management.add(ts, version)
		}
	}
	t.MySQL = tier(c.MySQL.Tier)
	if m := s.MySQL.latest(); m != nil {
		t.MySQL.Stale = s.MySQL.fresh() == nil
		for _, v := range *m {
			ts := TierServer{Name: v.Name, Address: v.Address, State: Up, Uptime: int64(v.Uptime.Seconds()),
				Version: strings.TrimSuffix(v.Version, "-cluster"), Detail: v.Error}
			if v.Error != "" {
				ts.State = Down
			}
			ts.NodeIDs = claim(v.Address, sharesHost(*m, v.Address, func(o sources.MySQLServer) string { return o.Address }), "mysqld")
			t.MySQL.add(ts, version)
		}
	}
	t.REST = tier(c.REST)
	if m := s.REST.latest(); m != nil {
		t.REST.Stale = s.REST.fresh() == nil
		for _, v := range *m {
			ts := TierServer{Name: v.Name, Address: v.Address, State: Up, Detail: v.Error}
			switch {
			case v.Error != "":
				ts.State = Down
			case !v.Healthy:
				ts.State, ts.Detail = Down, "answers, but cannot serve requests"
			}
			ts.NodeIDs = claim(v.Address, sharesHost(*m, v.Address, func(o sources.RESTServer) string { return o.Address }), "rdrs2")
			t.REST.add(ts, version)
		}
	}
	t.LakeSync = tier(c.LakeSync.Tier)
	if m := s.LakeSync.latest(); m != nil {
		t.LakeSync.Stale = s.LakeSync.fresh() == nil
		for _, v := range *m {
			ts := TierServer{Name: v.Name, Address: v.Address, State: Up, Detail: v.Error}
			switch {
			case v.Metrics == nil:
				ts.State = Down
			case !v.Metrics.Ready:
				ts.State, ts.Detail = Starting, v.NotReady
			case v.Metrics.Leading || len(*m) == 1:
				ts.Detail = "commits"
			default:
				ts.Detail = "stands by"
			}
			ts.NodeIDs = claim(v.Address, false, "lakesync")
			t.LakeSync.add(ts, version)
		}
	}
	if ndb != nil {
		t.Others = others(ndb, claimed, hosts)
		t.Links = links(ndb, t.NodeGroups, s.LinkRates)
	}
	return t
}

func tier(c config.Tier) Tier {
	return Tier{Configured: len(c.Addresses) > 0, Expected: c.Expected, Servers: []TierServer{}}
}

func (t *Tier) add(s TierServer, version map[int]string) {
	if s.Version == "" && len(s.NodeIDs) > 0 {
		s.Version = version[s.NodeIDs[0]]
	}
	if s.NodeIDs == nil {
		s.NodeIDs = []int{}
	}
	if s.State == Up {
		t.Ready++
	}
	t.Servers = append(t.Servers, s)
}

type mgmNode struct {
	Type, Status, Version, Address string
	Group, Phase                   int
}

// managementView is the answer of one management server that has one. They
// all describe the same cluster.
func managementView(servers []sources.ManagementServer) map[int]mgmNode {
	out := map[int]mgmNode{}
	for _, s := range servers {
		if len(s.Nodes) == 0 {
			continue
		}
		for _, n := range s.Nodes {
			out[n.ID] = mgmNode{Type: n.Type, Status: n.Status, Version: n.Version, Address: n.Address,
				Group: n.NodeGroup, Phase: n.StartPhase}
		}
		break
	}
	return out
}

// nodeGroups takes the state of a node from ndbinfo, or from the management
// server when that was asked later.
func nodeGroups(c *config.Config, ndb *sources.NDBSample, mgmNodes map[int]mgmNode, mgmNewer bool, remembered map[int]int) []NodeGroup {
	nodes := map[int]*DataNode{}
	get := func(id int) *DataNode {
		n := nodes[id]
		if n == nil {
			n = &DataNode{ID: id, State: Unknown}
			nodes[id] = n
		}
		return n
	}
	for id, m := range mgmNodes {
		if m.Type != "NDB" {
			continue
		}
		n := get(id)
		n.Version, n.Address, n.Phase = m.Version, m.Address, m.Phase
		n.State = managementState(m.Status)
		if n.State == Up {
			remembered[id] = m.Group
		}
	}
	if ndb != nil {
		for _, x := range ndb.ConfigNodes {
			if x.Type == "NDB" {
				n := get(x.NodeID)
				n.Name, _, _ = strings.Cut(x.Hostname, ".")
				if net.ParseIP(x.Hostname) != nil {
					n.Name = x.Hostname
				}
				if n.State == Unknown && ndb.Missing["nodes"] == "" {
					n.State = Down
				}
			}
		}
		for _, x := range ndb.Nodes {
			n := get(x.NodeID)
			n.Uptime = x.Uptime
			if !mgmNewer || n.State == Unknown {
				n.Phase, n.State = x.StartPhase, ndbState(x.Status)
			}
		}
		for _, x := range ndb.Processes {
			if n := nodes[x.NodeID]; n != nil {
				n.Version = strings.TrimPrefix(x.Version, "RonDB-")
				n.Address = uriHost(x.URI)
			}
		}
		for _, x := range ndb.Membership {
			remembered[x.NodeID] = x.Group
			if n := nodes[x.NodeID]; n != nil {
				n.President = x.PresidentNode == x.NodeID
			}
		}
	}
	list := make([]*DataNode, 0, len(nodes))
	for _, n := range nodes {
		list = append(list, n)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })

	// The slots of a node group have consecutive ids.
	slots := max(1, (len(list)+c.DataNodes.NodeGroups-1)/c.DataNodes.NodeGroups)
	groups := map[int]*NodeGroup{}
	for i := range c.DataNodes.NodeGroups {
		groups[i] = &NodeGroup{ID: i, Expected: c.DataNodes.ActiveReplicas, Nodes: []DataNode{}}
	}
	for i, n := range list {
		g, ok := remembered[n.ID]
		if !ok {
			g = i / slots
		}
		if groups[g] == nil {
			groups[g] = &NodeGroup{ID: g, Expected: c.DataNodes.ActiveReplicas, Nodes: []DataNode{}}
		}
		if n.Name == "" {
			n.Name = "node " + itoa(n.ID)
		}
		groups[g].Nodes = append(groups[g].Nodes, *n)
	}
	out := make([]NodeGroup, 0, len(groups))
	for _, g := range groups {
		markUnused(g)
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// markUnused tells the slots that are configured for more replicas later from
// nodes that are down. Which of the stopped ones is meant is not reported:
// the ones with the lowest ids are taken to be down.
func markUnused(g *NodeGroup) {
	running := 0
	for _, n := range g.Nodes {
		switch n.State {
		case Up:
			g.Started++
			running++
		case Starting, Stopping, Unknown:
			running++
		}
	}
	missing := g.Expected - running
	for i := range g.Nodes {
		if g.Nodes[i].State != Down {
			continue
		}
		if missing > 0 {
			missing--
		} else {
			g.Nodes[i].State = Unused
		}
	}
}

func managementState(s string) string {
	switch s {
	case "STARTED", "SINGLEUSER", "RESUME":
		return Up
	case "STARTING", "NOT_STARTED", "RESTARTING":
		return Starting
	case "SHUTTING_DOWN":
		return Stopping
	case "NO_CONTACT":
		return Down
	}
	return Unknown
}

func ndbState(s string) string {
	switch {
	case s == "STARTED" || s == "SINGLEUSER":
		return Up
	case strings.HasPrefix(s, "STOPPING"):
		return Stopping
	case s == "":
		return Unknown
	}
	return Starting // CMVMI, STARTING, NOTHING
}

func others(ndb *sources.NDBSample, claimed map[int]bool, hosts map[int]string) []Client {
	type key struct{ process, host string }
	by := map[key]*Client{}
	for _, p := range ndb.Processes {
		if claimed[p.NodeID] || p.Type == "NDB" || p.Type == "MGM" {
			continue
		}
		host := uriHost(p.URI)
		if h := hosts[p.NodeID]; h != "" && net.ParseIP(h) == nil {
			host, _, _ = strings.Cut(h, ".")
		}
		k := key{p.Name, host}
		if by[k] == nil {
			by[k] = &Client{Process: p.Name, Host: host, Version: strings.TrimPrefix(p.Version, "RonDB-")}
		}
		by[k].NodeIDs = append(by[k].NodeIDs, p.NodeID)
	}
	out := make([]Client, 0, len(by))
	for _, c := range by {
		sort.Ints(c.NodeIDs)
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].NodeIDs[0] < out[j].NodeIDs[0] })
	return out
}

func links(ndb *sources.NDBSample, groups []NodeGroup, rate map[linkKey]float64) []Link {
	kind := map[int]string{}
	for _, n := range ndb.ConfigNodes {
		if n.Type == "MGM" {
			kind[n.NodeID] = "MGM"
		}
	}
	for _, g := range groups {
		for _, n := range g.Nodes {
			if n.State != Unused {
				kind[n.ID] = "NDB"
			}
		}
	}
	out := []Link{}
	for _, l := range ndb.Links {
		if kind[l.RemoteID] == "" {
			continue
		}
		x := Link{From: l.NodeID, To: l.RemoteID, State: Down, Overloaded: l.Overloaded, Encrypted: l.Encrypted,
			Reconnects: max(0, l.ConnectCount-1), SendRate: Num(nan)}
		if l.Status == "CONNECTED" {
			x.State = Up
		}
		if r, ok := rate[linkKey{l.NodeID, l.RemoteID}]; ok {
			x.SendRate = Num(r)
		}
		out = append(out, x)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].From < out[j].From || out[i].From == out[j].From && out[i].To < out[j].To
	})
	return out
}

func process(ndb *sources.NDBSample, id int) *sources.Process {
	for i := range ndb.Processes {
		if ndb.Processes[i].NodeID == id {
			return &ndb.Processes[i]
		}
	}
	return nil
}

// uriHost is only used to match a process with a configured server and to
// show it. The dashboard never connects to it: a client can set its own.
func uriHost(uri string) string {
	u, err := url.Parse(uri)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

func uriPort(uri string) string {
	u, err := url.Parse(uri)
	if err != nil {
		return ""
	}
	return u.Port()
}

func sharesHost[T any](servers []T, address string, of func(T) string) bool {
	host, _, _ := net.SplitHostPort(address)
	n := 0
	for _, s := range servers {
		if h, _, _ := net.SplitHostPort(of(s)); h == host {
			n++
		}
	}
	return n > 1
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}
