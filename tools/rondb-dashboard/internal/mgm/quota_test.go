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
	"reflect"
	"strings"
	"testing"
	"time"
)

// conversation answers the requests of one connection in order.
func conversation(t *testing.T, replies ...string) (string, <-chan []string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	done := make(chan []string, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		r := bufio.NewReader(c)
		got := []string{}
		for _, reply := range replies {
			req := ""
			for {
				line, err := r.ReadString('\n')
				if err != nil || line == "\n" {
					break
				}
				req += line
			}
			got = append(got, req)
			c.Write([]byte(reply))
		}
		done <- got
	}()
	return l.Addr().String(), done
}

// Recorded from RonDB 26.10.3.
const (
	oneDatabase = "list quotas reply\nresult: Ok\nnum_rows: 10\nnextDatabaseId: 65\n\nDatabase Quotas for no such-db.x:y\n  databaseId = 64\n  databaseVersion = 1\n" +
		"  InMemorySize = 1 MByte\n  DiskSpaceSize = 2 GByte\n  RatePerSec = 3\n  MaxTransactionSize = 4\n  MaxParallelTransactions = 5\n  MaxParallelComplexQueries = 6\n\n"
	oneUser = "list user reply\nresult: Ok\nnum_rows: 8\nnextUserId: 66\n\nUser rate limits for dashadmin\n  userId = 65\n  userVersion = 1\n" +
		"  RatePerSec = 300\n  MaxTransactionSize = 1\n  MaxParallelTransactions = 2\n  MaxParallelComplexQueries = 3\n\n"
)

func TestQuotas(t *testing.T) {
	ctx := context.Background()
	addr, got := conversation(t, oneDatabase, "list quotas reply\nresult: Ok\nnum_rows: 0\n\n")
	q, err := Quotas(ctx, addr, Database)
	if want := []Quota{{"no such-db.x:y", Limits{1, 2, 3, 4, 5, 6}}}; err != nil || !reflect.DeepEqual(q, want) {
		t.Errorf("%v %v", q, err)
	}
	if want := []string{"list quotas\nnextDatabaseId: 0\n", "list quotas\nnextDatabaseId: 65\n"}; !reflect.DeepEqual(<-got, want) {
		t.Error("wrong requests")
	}
	addr, _ = conversation(t, oneUser, "list user reply\nresult: Ok\nnum_rows: 0\n\n")
	q, err = Quotas(ctx, addr, User)
	if want := []Quota{{"dashadmin", Limits{0, 0, 300, 1, 2, 3}}}; err != nil || !reflect.DeepEqual(q, want) {
		t.Errorf("%v %v", q, err)
	}
	for name, reply := range map[string]string{
		"a limit that is not a number": strings.Replace(oneDatabase, "= 3\n", "= x\n", 1),
		"a limit that is missing":      strings.Replace(oneDatabase, "RatePerSec", "Rate", 1),
		"another unit":                 strings.Replace(oneDatabase, "1 MByte", "1 GByte", 1),
		"a limit that is there twice":  strings.Replace(oneDatabase, "databaseId = 64", "RatePerSec = 9", 1),
		"the same entry for ever":      strings.Replace(oneDatabase, "Id: 65", "Id: 0", 1),
		"an old data node":             "list quotas reply\nresult: Rate Limits are not supported\nerror_code: 4572\n\n",
	} {
		addr, _ := conversation(t, reply)
		if q, err := Quotas(ctx, addr, Database); err == nil {
			t.Errorf("%s: %v", name, q)
		}
	}
}

func TestChangeQuota(t *testing.T) {
	ctx := context.Background()
	addr, got := conversation(t, "set quotas reply\nresult: Ok\n\n")
	if err := CreateQuota(ctx, addr, Database, Quota{"shop", Limits{MemoryMB: 100, RatePerSec: 7}}); err != nil {
		t.Error(err)
	}
	if want := "set quotas\ndatabase: shop\nin_memory_size: 100\non_disk_size: 0\nrate_per_sec: 7\nmax_transaction_size: 0\nmax_parallel_transactions: 0\nmax_parallel_complex_queries: 0\n"; (<-got)[0] != want {
		t.Error("wrong request to create")
	}
	addr, got = conversation(t, "alter user reply\nresult: Ok\n\n")
	if err := AlterQuota(ctx, addr, User, "ann", Limits{RatePerSec: 5, TransactionRows: 9}, Limits{RatePerSec: 6, TransactionRows: 9}); err != nil {
		t.Error(err)
	}
	if want := "alter user\nusername: ann\nrate_per_sec: 6\nmax_transaction_size: 4294967040\nmax_parallel_transactions: 4294967040\nmax_parallel_complex_queries: 4294967040\n"; (<-got)[0] != want {
		t.Error("a limit that is the same must be sent as unchanged")
	}
	for reply, want := range map[string]string{
		"drop quotas reply\nresult: Drop Database failed\nerror_code: 709\n\n": "it has no limits any more (error 709)",
		"drop quotas reply\nresult: Failed error_code: 1240\n\n":               "the tablespaces have no room for this disk quota (error 1240)",
		"result: Not supported\nerror_code: 4572\n\n":                          "a data node runs a version without this kind of limit (error 4572)",
		"drop quotas reply\nresult: Other\n\n":                                 "Other",
	} {
		addr, _ := conversation(t, reply)
		if err := DropQuota(ctx, addr, Database, "shop"); err == nil || err.Error() != want {
			t.Errorf("%q: %v", reply, err)
		}
	}
	addr, _ = conversation(t, "")
	if err := DropQuota(ctx, addr, Database, "shop"); !errors.Is(err, ErrUncertain) {
		t.Errorf("no answer: %v", err)
	}
}

func TestNothingIsSentForABadChange(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	addr, ctx := l.Addr().String(), context.Background()
	for _, name := range []string{"", " a", "a ", "a\nstop all: 1", "a\tb", "a/b", `"a"`, `a"`, "a\x00", "\xff", "a\u2028b", strings.Repeat("x", 65)} {
		if DropQuota(ctx, addr, Database, name) == nil {
			t.Errorf("%q is accepted", name)
		}
	}
	if DropQuota(ctx, addr, User, "$ann") == nil || CheckName(Database, "$ann") != nil {
		t.Error("$ is for the names of users")
	}
	if CheckName(Database, "a-b c.d:e=ü") != nil {
		t.Error("a good name is refused")
	}
	if CreateQuota(ctx, addr, Database, Quota{"a", Limits{MemoryMB: MaxLimit + 1}}) == nil ||
		CreateQuota(ctx, addr, User, Quota{"a", Limits{MemoryMB: 1}}) == nil {
		t.Error("a bad limit is accepted")
	}
	l.(*net.TCPListener).SetDeadline(time.Now().Add(50 * time.Millisecond))
	if c, err := l.Accept(); err == nil {
		c.Close()
		t.Error("the management server was called")
	}
}
