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
	"fmt"
	"maps"
	"net"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Limits are the quotas and rate limits of a database or a user. 0 means no
// limit.
type Limits struct {
	MemoryMB uint32 `json:"memoryMb"` // databases only
	DiskGB   uint32 `json:"diskGb"`   // databases only
	// RatePerSec is in microseconds of CPU time per second, as RonDB
	// estimates it from the work.
	RatePerSec uint32 `json:"ratePerSec"`
	// TransactionRows counts the rows that a transaction reads with a lock
	// or changes.
	TransactionRows uint32 `json:"transactionRows"`
	// Transactions is stored for a user, and ignored.
	Transactions uint32 `json:"transactions"`
	// ComplexQueries is stored, and ignored by RonDB 26.10.
	ComplexQueries uint32 `json:"complexQueries"`
}

const (
	// unchanged is a value in the protocol, RNIL in RonDB.
	unchanged = 0xffffff00
	// MaxLimit is the largest value of a limit.
	MaxLimit = unchanged - 1
)

type Quota struct {
	Name string `json:"name"`
	Limits
}

// Kind is what a quota is for.
type Kind string

const (
	Database Kind = "database"
	User     Kind = "user"
)

// ErrUncertain: the request was sent, and no answer says whether it worked.
var ErrUncertain = errors.New("the management server did not say whether the change was made")

const (
	// A change waits for a schema transaction of the data nodes.
	changeTimeout = 40 * time.Second
	// maxQuotas ends a listing that does not end by itself.
	maxQuotas = 100000
)

// CheckName refuses names that would reach RonDB as another name. The
// protocol has one argument per line, and removes spaces and double quotes
// around a value. A user is stored with a $ in front, unless it has one.
func CheckName(kind Kind, name string) error {
	switch {
	case name == "":
		return errors.New("the name is empty")
	case !utf8.ValidString(name) || utf8.RuneCountInString(name) > 64 || len(name) > 127:
		return errors.New("the name is too long or not valid UTF-8")
	case strings.TrimSpace(name) != name:
		return errors.New("the name starts or ends with a space")
	case strings.HasPrefix(name, `"`) || strings.HasSuffix(name, `"`):
		return errors.New("the name starts or ends with a double quote")
	case kind == User && strings.HasPrefix(name, "$"):
		return errors.New("the name of a user cannot start with $ here")
	case strings.ContainsRune(name, '/') || strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }):
		return errors.New("the name has a character that is not allowed")
	}
	return nil
}

// Quotas lists all databases or users that have limits.
func Quotas(ctx context.Context, addr string, kind Kind) ([]Quota, error) {
	c, err := dial(ctx, addr)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	defer context.AfterFunc(ctx, func() { c.Close() })()
	r := bufio.NewReader(c)
	command, next := "list quotas", "nextDatabaseId"
	if kind == User {
		command, next = "list user", "nextUserId"
	}
	out := []Quota{}
	for id := "0"; len(out) < maxQuotas; {
		c.SetDeadline(time.Now().Add(commandTimeout))
		reply, err := request(c, r, command+"\n"+next+": "+id+"\n\n", command+" reply")
		if err != nil {
			return nil, err
		}
		if reply["result"] != "Ok" {
			return nil, resultError(reply)
		}
		rows, err := strconv.Atoi(reply["num_rows"])
		if err != nil || rows < 0 || rows > 100 {
			return nil, errors.New("reply without a number of rows")
		}
		if rows == 0 {
			return out, nil
		}
		lines := make([]string, rows)
		for i := range lines {
			if lines[i], err = r.ReadString('\n'); err != nil {
				return nil, err
			}
		}
		q, err := parseQuota(kind, lines)
		if err != nil {
			return nil, err
		}
		out = append(out, q)
		if _, err := strconv.ParseUint(reply[next], 10, 32); err != nil || reply[next] == id {
			return nil, errors.New("reply without the next entry")
		}
		id = reply[next]
	}
	return nil, fmt.Errorf("more than %d entries", maxQuotas)
}

// parseQuota needs every field: a limit that is not understood must not look
// like no limit.
func parseQuota(kind Kind, lines []string) (Quota, error) {
	var q Quota
	title := "Database Quotas for "
	fields := map[string]*uint32{"RatePerSec": &q.RatePerSec, "MaxTransactionSize": &q.TransactionRows,
		"MaxParallelTransactions": &q.Transactions, "MaxParallelComplexQueries": &q.ComplexQueries}
	units := map[string]string{"InMemorySize": " MByte", "DiskSpaceSize": " GByte"}
	if kind == User {
		title = "User rate limits for "
	} else {
		fields["InMemorySize"], fields["DiskSpaceSize"] = &q.MemoryMB, &q.DiskGB
	}
	known := maps.Clone(fields)
	for _, line := range lines {
		if n, ok := strings.CutPrefix(line, title); ok {
			q.Name = strings.TrimSuffix(n, "\n")
			continue
		}
		k, v, _ := strings.Cut(strings.TrimSpace(line), " = ")
		if known[k] == nil {
			continue
		}
		to := fields[k]
		n, err := strconv.ParseUint(strings.TrimSuffix(v, units[k]), 10, 32)
		if err != nil || to == nil {
			return q, fmt.Errorf("%s has the value %q", k, v)
		}
		*to = uint32(n)
		delete(fields, k)
	}
	if q.Name == "" || len(fields) > 0 {
		return q, errors.New("reply without a name or a limit")
	}
	return q, nil
}

// CreateQuota gives limits to a database or user that has none.
func CreateQuota(ctx context.Context, addr string, kind Kind, q Quota) error {
	if err := q.Limits.check(kind); err != nil {
		return err
	}
	return writeQuota(ctx, addr, "set", kind, q)
}

// AlterQuota changes the limits that differ from before, and leaves the
// others as they are now.
func AlterQuota(ctx context.Context, addr string, kind Kind, name string, before, after Limits) error {
	if err := after.check(kind); err != nil {
		return err
	}
	keep := func(b uint32, a *uint32) {
		if b == *a {
			*a = unchanged
		}
	}
	keep(before.MemoryMB, &after.MemoryMB)
	keep(before.DiskGB, &after.DiskGB)
	keep(before.RatePerSec, &after.RatePerSec)
	keep(before.TransactionRows, &after.TransactionRows)
	keep(before.Transactions, &after.Transactions)
	keep(before.ComplexQueries, &after.ComplexQueries)
	return writeQuota(ctx, addr, "alter", kind, Quota{name, after})
}

func (l Limits) check(kind Kind) error {
	if max(l.MemoryMB, l.DiskGB, l.RatePerSec, l.TransactionRows, l.Transactions, l.ComplexQueries) > MaxLimit {
		return fmt.Errorf("a limit is larger than %d", uint32(MaxLimit))
	}
	if kind == User && (l.MemoryMB != 0 || l.DiskGB != 0) {
		return errors.New("a user has no quota for memory or disk")
	}
	return nil
}

// DropQuota removes all limits of a database or user, not the database or user.
func DropQuota(ctx context.Context, addr string, kind Kind, name string) error {
	return writeQuota(ctx, addr, "drop", kind, Quota{Name: name})
}

func writeQuota(ctx context.Context, addr, verb string, kind Kind, q Quota) error {
	if err := CheckName(kind, q.Name); err != nil {
		return err
	}
	var command string
	args := ""
	if kind == User {
		command = verb + " user"
		args = "username: " + q.Name + "\n"
	} else {
		command = verb + " quotas"
		args = "database: " + q.Name + "\n"
	}
	if verb != "drop" {
		if kind == Database {
			args += fmt.Sprintf("in_memory_size: %d\non_disk_size: %d\n", q.MemoryMB, q.DiskGB)
		}
		args += fmt.Sprintf("rate_per_sec: %d\nmax_transaction_size: %d\nmax_parallel_transactions: %d\nmax_parallel_complex_queries: %d\n",
			q.RatePerSec, q.TransactionRows, q.Transactions, q.ComplexQueries)
	}
	c, err := dial(ctx, addr)
	if err != nil {
		return err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(changeTimeout))
	reply, err := request(c, bufio.NewReader(c), command+"\n"+args+"\n", command+" reply")
	if errors.Is(err, ErrNeedsTLS) || errors.Is(err, ErrStarting) {
		return err
	}
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUncertain, err)
	}
	if reply["result"] != "Ok" {
		return resultError(reply)
	}
	return nil
}

// request is command for the quota commands. A server or cluster that is too
// old for them answers without the header line.
func request(c net.Conn, r *bufio.Reader, req, header string) (map[string]string, error) {
	if _, err := c.Write([]byte(req)); err != nil {
		return nil, err
	}
	if b, err := r.Peek(len("result: ")); err == nil && string(b) == "result: " {
		return replyLines(r)
	}
	return readReply(r, header)
}

func resultError(reply map[string]string) error {
	msg, code, onSameLine := strings.Cut(reply["result"], "error_code:")
	if !onSameLine {
		code = reply["error_code"]
	}
	msg = strings.TrimSpace(msg)
	if msg == "" {
		msg = "no result"
	}
	if code = strings.TrimSpace(code); code != "" {
		if text := quotaErrors[code]; text != "" {
			msg = text
		}
		msg += " (error " + code + ")"
	}
	return errors.New(msg)
}

// quotaErrors are the errors with a remedy, by the texts of ndberror.cpp. The
// management server only sends the number.
var quotaErrors = map[string]string{
	"1235": "the data nodes have no room for another rate limit",
	"1236": "the data nodes have no room for this rate limit",
	"1238": "the data nodes cannot give this much memory",
	"1239": "the data nodes cannot give this much memory",
	"1240": "the tablespaces have no room for this disk quota",
	"1241": "the tablespaces have no room for this disk quota",
	"709":  "it has no limits any more",
	"4572": "a data node runs a version without this kind of limit",
}
