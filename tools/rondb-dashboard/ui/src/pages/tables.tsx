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

import { type TableRow, type Tables, useApi } from "../api";
import { Frame } from "../app";
import { Card, type Column, Table } from "../components";
import { bytes, num } from "../format";

const SKEW = 4;

const columns: Column<TableRow>[] = [
  {
    key: "name",
    title: "Table",
    sort: (t) => `${t.database}.${t.name}`,
    cell: (t) => (
      <>
        {t.database}.<b>{t.name}</b>
      </>
    ),
  },
  { key: "memory", title: "Memory", hint: "Of one replica, without ordered indexes that belong to other rows", number: true, sort: (t) => t.memory, cell: (t) => bytes(t.memory) },
  { key: "free", title: "Of that free", number: true, sort: (t) => t.free, cell: (t) => bytes(t.free) },
  { key: "disk", title: "Disk", number: true, sort: (t) => t.disk, cell: (t) => (t.disk ? bytes(t.disk) : "–") },
  { key: "partitions", title: "Partitions", number: true, sort: (t) => t.partitions, cell: (t) => t.partitions || "–" },
  { key: "reads", title: "Reads/s", hint: "Unlocking a row counts too", number: true, sort: (t) => t.reads ?? -1, cell: (t) => num(t.reads) },
  { key: "writes", title: "Writes/s", hint: "Each replica counts a write", number: true, sort: (t) => t.writes ?? -1, cell: (t) => num(t.writes) },
  { key: "scans", title: "Fragment scans/s", number: true, sort: (t) => t.scans ?? -1, cell: (t) => num(t.scans) },
  {
    key: "skew",
    title: "Busiest fragment",
    hint: "Load of the busiest fragment compared with the mean of the table",
    number: true,
    sort: (t) => t.skew,
    cell: (t) =>
      t.skew ? (
        <>
          {t.skew >= SKEW && <span className="tag hot">Hot</span>} {num(t.skew)}× mean
        </>
      ) : (
        "–"
      ),
  },
  {
    key: "options",
    title: "Options",
    cell: (t) => (
      <span className="tags">
        {t.fullyReplicated && <span className="tag">Fully replicated</span>}
        {!t.fullyReplicated && t.readBackup && <span className="tag">Read backup</span>}
      </span>
    ),
  },
];

export function TablesPage() {
  const { data, error } = useApi<Tables>("tables", 30_000);
  return (
    <Frame title="Tables" text="What takes the memory, and which tables get the load." data={data} error={error}>
      {(d) => (
        <Card
          title="Tables"
          note={`Sizes are for one replica. The load is the mean of the last ${d.loadMinutes} minutes over all replicas, so with two replicas a write counts twice. RonDB does not count here what its query threads read and scan, so these numbers can be lower than on the Overview. The busiest fragment is shown from 1,000 operations per second on.`}
        >
          <Table
            rows={d.tables}
            columns={columns}
            id={(t) => `${t.database}.${t.name}`}
            initial="memory"
            limit={50}
            search={(t) => `${t.database}.${t.name}`}
            searchLabel="Filter by name"
            empty="The cluster has no tables, or they cannot be read."
          />
        </Card>
      )}
    </Frame>
  );
}
