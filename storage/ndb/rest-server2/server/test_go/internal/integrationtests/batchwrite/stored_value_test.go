/*
 * Copyright (C) 2026, 2026 Hopsworks AB
 *
 * This program is free software; you can redistribute it and/or
 * modify it under the terms of the GNU General Public License
 * as published by the Free Software Foundation; either version 2
 * of the License, or (at your option) any later version.
 *
 * This program is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 * GNU General Public License for more details.
 *
 * You should have received a copy of the GNU General Public License
 * along with this program; if not, write to the Free Software
 * Foundation, Inc., 51 Franklin Street, Fifth Floor, Boston, MA  02110-1301,
 * USA.
 */

package batchwrite

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"testing"

	"hopsworks.ai/rdrs2/internal/config"
	"hopsworks.ai/rdrs2/internal/integrationtests/testclient"
	"hopsworks.ai/rdrs2/internal/testutils"
	"hopsworks.ai/rdrs2/resources/testdbs"
)

type storedOp struct {
	table   string
	op      string
	key     map[string]any
	columns [][2]any // in the order they are sent
}

// sendStoredOps sends the operations as one batch and returns the code of
// each operation.
func sendStoredOps(t *testing.T, verb, url string, ops ...storedOp) []int32 {
	t.Helper()
	operations := []map[string]any{}
	for _, op := range ops {
		filters := []map[string]any{}
		for column, value := range op.key {
			filters = append(filters, map[string]any{"column": column, "value": value})
		}
		body := map[string]any{"filters": filters}
		if op.columns != nil {
			columns := []map[string]any{}
			for _, c := range op.columns {
				columns = append(columns, map[string]any{"column": c[0], "value": c[1]})
			}
			body["writeColumns"] = columns
		}
		operations = append(operations, map[string]any{
			"method":       config.PK_HTTP_VERB,
			"relative-url": testdbs.DB004 + "/" + op.table + "/" + op.op,
			"body":         body,
		})
	}
	request, err := json.Marshal(map[string]any{"operations": operations})
	if err != nil {
		t.Fatal(err)
	}
	_, resp := testclient.SendHttpRequest(t, verb, url, string(request), "",
		http.StatusOK, http.StatusBadRequest)
	var reply struct {
		Result []struct {
			Code int32 `json:"code"`
		} `json:"result"`
	}
	if err := json.Unmarshal(resp, &reply); err != nil || len(reply.Result) != len(ops) {
		t.Fatalf("a batch of %d operations is answered with %.300s (%v)", len(ops), resp, err)
	}
	codes := []int32{}
	for _, r := range reply.Result {
		codes = append(codes, r.Code)
	}
	return codes
}

func mustStore(t *testing.T, ops ...storedOp) {
	t.Helper()
	for i, code := range sendStoredOps(t, config.PK_HTTP_VERB, testutils.NewBatchWriteURL(), ops...) {
		if code != http.StatusOK {
			t.Fatalf("operation %d (%s) is answered with %d", i, ops[i].op, code)
		}
	}
}

func createStored(t *testing.T, table, columns string) {
	t.Helper()
	name := testdbs.DB004 + "." + table
	if err := testutils.RunQueriesOnDataCluster(fmt.Sprintf(
		"DROP TABLE IF EXISTS %[1]s; CREATE TABLE %[1]s (%[2]s) ENGINE=ndbcluster;", name, columns)); err != nil {
		t.Fatalf("create %s: %v", table, err)
	}
	t.Cleanup(func() { _ = testutils.RunQueriesOnDataCluster("DROP TABLE IF EXISTS " + name + ";") })
}

// The MySQL server reads back the bytes of every BLOB that was sent, for
// values stored in the row, in one part and in many parts.
func TestBatchWriteBlobStoredBytes(t *testing.T) {
	const table = "stored_blob"
	createStored(t, table, "id INT NOT NULL PRIMARY KEY, a LONGBLOB, b LONGBLOB")
	mysql, err := testutils.CreateMySQLConnectionDataCluster()
	if err != nil {
		t.Fatal(err)
	}
	defer mysql.Close()

	random := rand.New(rand.NewSource(1))
	value := func(size int) []byte {
		v := make([]byte, size)
		random.Read(v)
		return v
	}
	op := func(kind string, id int, a, b []byte) storedOp {
		return storedOp{table, kind, map[string]any{"id": id}, [][2]any{
			{"a", base64.StdEncoding.EncodeToString(a)}, {"b", base64.StdEncoding.EncodeToString(b)}}}
	}
	check := func(what string, id int, a, b []byte) {
		t.Helper()
		var gotA, gotB []byte
		if err := mysql.QueryRow(fmt.Sprintf("SELECT a, b FROM %s.%s WHERE id = %d", testdbs.DB004, table, id)).
			Scan(&gotA, &gotB); err != nil {
			t.Fatalf("%s: row %d: %v", what, id, err)
		}
		if string(gotA) != string(a) || string(gotB) != string(b) {
			t.Errorf("%s: row %d does not hold the values that were sent (%d and %d bytes)", what, id, len(a), len(b))
		}
	}

	id := 0
	for _, size := range []int{0, 1, 100, 256, 257, 5000, 60000, 300000} {
		for _, kind := range []string{config.PK_INSERT_OPERATION, config.PK_UPDATE_OPERATION, config.PK_WRITE_OPERATION} {
			id++
			if kind == config.PK_UPDATE_OPERATION {
				mustStore(t, op(config.PK_INSERT_OPERATION, id, value(size), value(size)))
			}
			a, b := value(size), value(size/2)
			mustStore(t, op(kind, id, a, b))
			check(fmt.Sprintf("%s of %d bytes", kind, size), id, a, b)
		}
	}

	var ops []storedOp
	var values [][2][]byte
	for i := 0; i < 50; i++ {
		v := [2][]byte{value(100 * i), value(3000)}
		values = append(values, v)
		ops = append(ops, op(config.PK_WRITE_OPERATION, 1000+i, v[0], v[1]))
	}
	mustStore(t, ops...)
	for i, v := range values {
		check("batch", 1000+i, v[0], v[1])
	}
}
