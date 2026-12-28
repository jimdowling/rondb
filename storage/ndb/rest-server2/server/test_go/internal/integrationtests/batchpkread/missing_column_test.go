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

package batchpkread

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"hopsworks.ai/rdrs2/internal/config"
	"hopsworks.ai/rdrs2/internal/integrationtests/testclient"
	"hopsworks.ai/rdrs2/internal/testutils"
	"hopsworks.ai/rdrs2/resources/testdbs"
)

// RONDB-1206: a column or table that is not there and a row that is not there
// both have the code 404. Only the first has a message.
func TestBatchMissingColumnHasMessage(t *testing.T) {
	const table = "missing_column"
	name := testdbs.DB004 + "." + table
	if err := testutils.RunQueriesOnDataCluster(fmt.Sprintf("DROP TABLE IF EXISTS %[1]s;"+
		" CREATE TABLE %[1]s (id INT NOT NULL PRIMARY KEY, `a\"b` INT, `c\\d` INT) ENGINE=ndbcluster;"+
		" INSERT INTO %[1]s VALUES (1, 2, 3);", name)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = testutils.RunQueriesOnDataCluster("DROP TABLE IF EXISTS " + name + ";") })

	operation := func(table string, id int, columns ...string) map[string]any {
		body := map[string]any{"filters": []any{map[string]any{"column": "id", "value": id}}}
		if len(columns) > 0 {
			read := []any{}
			for _, column := range columns {
				read = append(read, map[string]any{"column": column})
			}
			body["readColumns"] = read
		}
		return map[string]any{"method": config.PK_HTTP_VERB,
			"relative-url": testdbs.DB004 + "/" + table + "/" + config.PK_DB_OPERATION, "body": body}
	}
	last := operation(table, 1)
	last["body"].(map[string]any)["operationId"] = `q"1\`
	request, err := json.Marshal(map[string]any{"operations": []any{
		operation(table, 1, "id", "gone"), operation(table, 5, "id"), operation(table+"2", 1, "id"),
		last,
	}})
	if err != nil {
		t.Fatal(err)
	}
	_, resp := testclient.SendHttpRequest(t, config.BATCH_HTTP_VERB, testutils.NewBatchReadURL(),
		string(request), "", http.StatusOK)
	var reply struct {
		Result []struct {
			Code    int
			Message *string
			Body    struct {
				OperationID string `json:"operationId"`
				Data        map[string]int
			}
		}
	}
	if err := json.Unmarshal(resp, &reply); err != nil || len(reply.Result) != 4 {
		t.Fatalf("%s: %v", resp, err)
	}
	r := reply.Result
	if r[0].Code != http.StatusNotFound || r[0].Message == nil || !strings.Contains(*r[0].Message, "gone") {
		t.Errorf("missing column: %s", resp)
	}
	if r[1].Code != http.StatusNotFound || r[1].Message != nil {
		t.Errorf("missing row: %s", resp)
	}
	if r[2].Code != http.StatusNotFound || r[2].Message == nil {
		t.Errorf("missing table: %s", resp)
	}
	if r[3].Code != http.StatusOK || r[3].Message != nil || r[3].Body.OperationID != `q"1\` ||
		r[3].Body.Data["a\"b"] != 2 || r[3].Body.Data["c\\d"] != 3 {
		t.Errorf("names that need an escape: %s", resp)
	}
}
