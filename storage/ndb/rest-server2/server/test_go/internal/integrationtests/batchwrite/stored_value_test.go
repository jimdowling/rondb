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

// A YEAR takes one byte: storing it leaves the other columns of the row and
// the key as they were sent, whatever the order of the columns.
func TestBatchWriteYearLeavesOtherColumns(t *testing.T) {
	createStored(t, "stored_year", "id INT NOT NULL PRIMARY KEY, y YEAR NOT NULL, "+
		"a TINYINT UNSIGNED NOT NULL, b TINYINT UNSIGNED NOT NULL, n INT NOT NULL, y2 YEAR NOT NULL, m INT NOT NULL")
	createStored(t, "stored_year_first", "y YEAR NOT NULL, id INT NOT NULL PRIMARY KEY, n INT NOT NULL")
	createStored(t, "stored_year_key", "y YEAR NOT NULL, id INT NOT NULL, n INT NOT NULL, PRIMARY KEY (y, id)")
	mysql, err := testutils.CreateMySQLConnectionDataCluster()
	if err != nil {
		t.Fatal(err)
	}
	defer mysql.Close()
	count := func(table, where string) int {
		t.Helper()
		var rows int
		if err := mysql.QueryRow(fmt.Sprintf("SELECT COUNT(*) FROM %s.%s WHERE %s", testdbs.DB004, table, where)).
			Scan(&rows); err != nil {
			t.Fatal(err)
		}
		return rows
	}

	const n = 0x12345678
	columns := [][2]any{{"y", 2026}, {"a", 201}, {"b", 202}, {"n", n}, {"y2", 1901}, {"m", n}}
	reversed := [][2]any{}
	for i := len(columns) - 1; i >= 0; i-- {
		reversed = append(reversed, columns[i])
	}
	for id, order := range [][][2]any{columns, reversed} {
		mustStore(t, storedOp{"stored_year", config.PK_INSERT_OPERATION, map[string]any{"id": id}, order})
		if count("stored_year", fmt.Sprintf(
			"id = %d AND y = 2026 AND a = 201 AND b = 202 AND n = %[2]d AND y2 = 1901 AND m = %[2]d", id, n)) != 1 {
			t.Errorf("row %d does not hold the values that were sent", id)
		}
	}

	mustStore(t, storedOp{"stored_year_first", config.PK_INSERT_OPERATION, map[string]any{"id": 77}, [][2]any{{"y", 2155}, {"n", n}}})
	if count("stored_year_first", fmt.Sprintf("id = 77 AND y = 2155 AND n = %d", n)) != 1 {
		t.Errorf("the row with key 77 is not stored under its key")
	}

	// a map has no order: repeat, so that both orders of the key are sent
	for id := n; id < n+20; id++ {
		mustStore(t, storedOp{"stored_year_key", config.PK_INSERT_OPERATION, map[string]any{"y": 2000, "id": id}, [][2]any{{"n", id}}})
	}
	if rows := count("stored_year_key", fmt.Sprintf("y = 2000 AND id = n AND id >= %d", n)); rows != 20 {
		t.Errorf("%d of 20 rows are stored under the key that was sent", rows)
	}
}

// A TIME out of range is refused. Changed to the nearest limit, it would be
// the key of the row at the limit.
func TestBatchWriteTimeOutOfRange(t *testing.T) {
	const table = "stored_time"
	createStored(t, table, "k TIME NOT NULL PRIMARY KEY, v TIME")
	mysql, err := testutils.CreateMySQLConnectionDataCluster()
	if err != nil {
		t.Fatal(err)
	}
	defer mysql.Close()
	limits := []string{"838:59:59", "-838:59:59"}
	for _, k := range limits {
		mustStore(t, storedOp{table, config.PK_INSERT_OPERATION, map[string]any{"k": k}, [][2]any{{"v", k}}})
	}
	for _, k := range []string{"839:00:00", "-839:00:00", "2000:00:00"} {
		if codes := sendStoredOps(t, config.BATCH_DELETE_HTTP_VERB, testutils.NewBatchDeleteURL(),
			storedOp{table, config.PK_DELETE_OPERATION, map[string]any{"k": k}, nil}); codes[0] != http.StatusBadRequest {
			t.Errorf("a delete of the key %s is answered with %d, want 400", k, codes[0])
		}
		if codes := sendStoredOps(t, config.PK_HTTP_VERB, testutils.NewBatchWriteURL(),
			storedOp{table, config.PK_WRITE_OPERATION, map[string]any{"k": "00:00:01"}, [][2]any{{"v", k}}}); codes[0] != http.StatusBadRequest {
			t.Errorf("a write of the value %s is answered with %d, want 400", k, codes[0])
		}
	}
	var rows int
	if err := mysql.QueryRow(fmt.Sprintf("SELECT COUNT(*) FROM %s.%s WHERE k = v", testdbs.DB004, table)).
		Scan(&rows); err != nil || rows != len(limits) {
		t.Errorf("%d rows are left, want %d (%v)", rows, len(limits), err)
	}
}

// An append to a full ring overwrites a row. The columns it does not name get
// their default, not the value of the overwritten row.
func TestBatchWriteRingAppendDefaults(t *testing.T) {
	const ring = "stored_ring"
	columns := "id INT NOT NULL, slot INT NOT NULL DEFAULT 0, meta VARBINARY(64), v VARCHAR(20), n INT, " +
		"d INT NOT NULL DEFAULT 7, s VARCHAR(20) NOT NULL DEFAULT 'none', PRIMARY KEY (id, slot)"
	create := func(table, columns string) {
		t.Helper()
		name := testdbs.DB004 + "." + table
		if err := testutils.RunQueriesOnDataCluster(fmt.Sprintf("DROP TABLE IF EXISTS %[1]s; CREATE TABLE %[1]s (%[2]s) "+
			"ENGINE=ndbcluster COMMENT='NDB_TABLE=MAX_ROWS_PER_PK=2@slot@meta';", name, columns)); err != nil {
			t.Fatalf("create %s: %v", table, err)
		}
		t.Cleanup(func() { _ = testutils.RunQueriesOnDataCluster("DROP TABLE IF EXISTS " + name + ";") })
	}
	create(ring, columns)
	create("stored_ring_required", "id INT NOT NULL, slot INT NOT NULL DEFAULT 0, meta VARBINARY(64), v INT, "+
		"r INT NOT NULL, PRIMARY KEY (id, slot)")
	mysql, err := testutils.CreateMySQLConnectionDataCluster()
	if err != nil {
		t.Fatal(err)
	}
	defer mysql.Close()

	appendRow := func(table string, columns ...[2]any) int32 {
		t.Helper()
		return sendStoredOps(t, config.PK_HTTP_VERB, testutils.NewBatchWriteURL(),
			storedOp{table, "ring-append", map[string]any{"id": 1}, columns})[0]
	}
	for i := 0; i < 2; i++ {
		if code := appendRow(ring, [2]any{"v", "old"}, [2]any{"n", 42}, [2]any{"d", 42}, [2]any{"s", "old"}); code != http.StatusOK {
			t.Fatalf("append %d is answered with %d", i, code)
		}
	}
	for i := 0; i < 2; i++ {
		if code := appendRow(ring, [2]any{"v", "new"}); code != http.StatusOK {
			t.Fatalf("append %d without the other columns is answered with %d", i, code)
		}
		var rows int
		if err := mysql.QueryRow(fmt.Sprintf(
			"SELECT COUNT(*) FROM %s.%s WHERE id = 1 AND v = 'new' AND n IS NULL AND d = 7 AND s = 'none'",
			testdbs.DB004, ring)).Scan(&rows); err != nil || rows != i+1 {
			t.Errorf("%d rows have the defaults after %d appends without the other columns (%v)", rows, i+1, err)
		}
	}

	if code := appendRow("stored_ring_required", [2]any{"v", 1}); code != http.StatusBadRequest {
		t.Errorf("an append without a value for a column that has no default is answered with %d, want 400", code)
	}
	if code := appendRow("stored_ring_required", [2]any{"v", 1}, [2]any{"r", 1}); code != http.StatusOK {
		t.Errorf("an append with every required column is answered with %d", code)
	}
}
