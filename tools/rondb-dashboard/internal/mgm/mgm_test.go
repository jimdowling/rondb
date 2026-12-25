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

package mgm

import (
	"bufio"
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"
)

// server answers one request with reply and returns what it received.
func server(t *testing.T, reply string, stay bool) (string, <-chan string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	got := make(chan string, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		r := bufio.NewReader(c)
		var req strings.Builder
		for {
			line, err := r.ReadString('\n')
			if err != nil || line == "\n" {
				break
			}
			req.WriteString(line)
		}
		got <- req.String()
		c.Write([]byte(reply))
		if stay {
			r.ReadByte()
		}
	}()
	return l.Addr().String(), got
}

// Recorded from RonDB 26.10.3, shortened to three nodes.
const recorded = `node status
nodes: 3
node.1.type: NDB
node.1.status: STARTED
node.1.version: 1706499
node.1.mysql_version: 1706499
node.1.startphase: 0
node.1.dynamic_id: -1
node.1.node_group: 0
node.1.connect_count: 0
node.1.address: 10.244.1.5
node.3.type: NDB
node.3.status: NO_CONTACT
node.3.version: 0
node.3.startphase: 0
node.3.node_group: 0
node.3.address: 
node.65.type: MGM
node.65.status: CONNECTED
node.65.version: 1706499
node.65.address: 10.244.4.3

`

func TestStatus(t *testing.T) {
	addr, got := server(t, recorded, false)
	nodes, err := Status(context.Background(), addr)
	if err != nil {
		t.Fatal(err)
	}
	if req := <-got; req != "get status\ntypes: NDB MGM API\n" {
		t.Errorf("request %q", req)
	}
	if len(nodes) != 3 || nodes[0] != (Node{ID: 1, Type: "NDB", Status: "STARTED", Version: "26.10.3", Address: "10.244.1.5"}) {
		t.Errorf("%+v", nodes)
	}
	if nodes[1].Version != "" || nodes[1].Status != "NO_CONTACT" {
		t.Errorf("%+v", nodes[1])
	}
}

func TestStatusRefusals(t *testing.T) {
	for reply, want := range map[string]error{
		"Authorization failed\nError: Requires TLS\n\n":                            ErrNeedsTLS,
		"Management server not ready\nError: Waiting for arbitrator selection\n\n": ErrStarting,
	} {
		addr, _ := server(t, reply, false)
		if _, err := Status(context.Background(), addr); !errors.Is(err, want) {
			t.Errorf("%q: %v", reply, err)
		}
	}
	for _, reply := range []string{"", "node status\n", "node status\nnodes: 2\nnode.1.type: NDB\n\n", "HTTP/1.1 400\n\n"} {
		addr, _ := server(t, reply, false)
		if _, err := Status(context.Background(), addr); err == nil {
			t.Errorf("%q accepted", reply)
		}
	}
}

func TestListen(t *testing.T) {
	addr, _ := server(t, "listen event\nresult: 0\n\n<PING>\nNode 1: Started\n\nNode 2: Stopped\n", true)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	connected := false
	var lines []string
	Listen(ctx, addr, func() { connected = true }, func(l string) {
		if lines = append(lines, l); len(lines) == 2 {
			cancel()
		}
	})
	if !connected || strings.Join(lines, "|") != "Node 1: Started|Node 2: Stopped" {
		t.Errorf("connected %v, lines %q", connected, lines)
	}

	addr, _ = server(t, "listen event\nresult: -1\nmsg: Unknown category\n\n", false)
	err := Listen(context.Background(), addr, func() { t.Error("connected") }, nil)
	if err == nil || !strings.Contains(err.Error(), "Unknown category") {
		t.Error(err)
	}
}
