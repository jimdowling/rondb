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

// Package mgm is a client of the RonDB management server. It reads the state
// of the nodes and the cluster log, and reads and changes quotas.
//
// The management protocol has no authentication and has commands that stop the
// cluster. Only the commands of the functions below are implemented, and there
// is deliberately no function that sends an arbitrary command.
package mgm

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"time"
)

var (
	// ErrNeedsTLS: the server only accepts connections with a node certificate.
	ErrNeedsTLS = errors.New("the management server requires TLS")
	// ErrStarting: the server waits for the cluster to select an arbitrator.
	ErrStarting = errors.New("the management server is starting")
)

const (
	commandTimeout = 5 * time.Second
	// The server sends <PING> to idle listeners at least this often.
	pingTimeout = 5 * time.Minute
)

// Node is one node of the cluster configuration as the management server sees it.
type Node struct {
	ID         int
	Type       string // NDB, MGM or API
	Status     string
	Version    string // empty when the node is not connected
	NodeGroup  int
	StartPhase int
	Address    string
}

// Status returns the state of all configured nodes.
func Status(ctx context.Context, addr string) ([]Node, error) {
	c, err := dial(ctx, addr)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	r := bufio.NewReader(c)
	reply, err := command(c, r, "get status\ntypes: NDB MGM API\n\n", "node status")
	if err != nil {
		return nil, err
	}
	return parseStatus(reply)
}

// eventFilter leaves out the periodic statistics.
const eventFilter = "STARTUP=15 SHUTDOWN=15 NODERESTART=15 CONNECTION=8 CHECKPOINT=7 INFO=7 ERROR=15 CONGESTION=15 BACKUP=15 SCHEMA=15"

// Listen calls event with every line of the cluster log until the connection
// breaks or ctx ends, and connected before the first one. The server supplies
// neither a time nor a severity.
func Listen(ctx context.Context, addr string, connected func(), event func(line string)) error {
	c, err := dial(ctx, addr)
	if err != nil {
		return err
	}
	defer c.Close()
	defer context.AfterFunc(ctx, func() { c.Close() })()
	r := bufio.NewReader(c)
	reply, err := command(c, r, "listen event\nparsable: 0\nfilter: "+eventFilter+"\n\n", "listen event")
	if err != nil {
		return err
	}
	if reply["result"] != "0" {
		return fmt.Errorf("listen event: %s", reply["msg"])
	}
	connected()
	for {
		c.SetReadDeadline(time.Now().Add(pingTimeout))
		line, err := r.ReadString('\n')
		if err != nil {
			return err
		}
		if line = strings.TrimSpace(line); line != "" && line != "<PING>" {
			event(line)
		}
	}
}

func dial(ctx context.Context, addr string) (net.Conn, error) {
	d := net.Dialer{Timeout: commandTimeout}
	c, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	c.SetDeadline(time.Now().Add(commandTimeout))
	return c, nil
}

// command sends a request and reads the reply up to its empty line.
func command(c net.Conn, r *bufio.Reader, request, header string) (map[string]string, error) {
	if _, err := c.Write([]byte(request)); err != nil {
		return nil, err
	}
	return readReply(r, header)
}

func readReply(r *bufio.Reader, header string) (map[string]string, error) {
	first, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	first = strings.TrimSpace(first)
	reply, err := replyLines(r)
	if err != nil {
		return nil, err
	}
	switch first {
	case header:
		return reply, nil
	case "Authorization failed":
		return nil, ErrNeedsTLS
	case notReadyReply:
		return nil, ErrStarting
	}
	return nil, fmt.Errorf("unexpected reply %q", first)
}

func replyLines(r *bufio.Reader) (map[string]string, error) {
	reply := map[string]string{}
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		if line = strings.TrimSpace(line); line == "" {
			break
		}
		k, v, _ := strings.Cut(line, ":")
		reply[k] = strings.TrimSpace(v)
	}
	return reply, nil
}

func parseStatus(reply map[string]string) ([]Node, error) {
	n, err := strconv.Atoi(reply["nodes"])
	if err != nil {
		return nil, errors.New("reply without a number of nodes")
	}
	byID := map[int]*Node{}
	for k, v := range reply {
		p := strings.SplitN(k, ".", 3)
		if len(p) != 3 || p[0] != "node" {
			continue
		}
		id, err := strconv.Atoi(p[1])
		if err != nil {
			continue
		}
		node := byID[id]
		if node == nil {
			node = &Node{ID: id}
			byID[id] = node
		}
		num, _ := strconv.Atoi(v)
		switch p[2] {
		case "type":
			node.Type = v
		case "status":
			node.Status = v
		case "version":
			node.Version = version(num)
		case "node_group":
			node.NodeGroup = num
		case "startphase":
			node.StartPhase = num
		case "address":
			node.Address = v
		}
	}
	if len(byID) != n {
		return nil, fmt.Errorf("reply announces %d nodes and has %d", n, len(byID))
	}
	nodes := make([]Node, 0, n)
	for _, node := range byID {
		nodes = append(nodes, *node)
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].ID < nodes[j].ID })
	return nodes, nil
}

func version(v int) string {
	if v == 0 {
		return ""
	}
	return fmt.Sprintf("%d.%d.%d", v>>16, v>>8&0xff, v&0xff)
}
