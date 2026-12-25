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

import { type Transactions, useApi } from "../api";
import { Frame } from "../app";
import { Card, Table } from "../components";
import { clock, duration, millis, num } from "../format";

export function TransactionsPage() {
  const { data, error } = useApi<Transactions>("transactions");
  return (
    <Frame title="Transactions" text="Transactions that are open right now, and who waits for whom." data={data} error={error}>
      {(d) => (
        <>
          <Card title="Lock waits" note={`A snapshot of ${clock(d.taken)}. Short waits come and go between two snapshots.`}>
            <Table
              rows={d.waits}
              id={(w) => `${w.node}-${w.waiter}-${w.row}-${w.table}`}
              empty="No transaction waits for a lock."
              columns={[
                { key: "wait", title: "Waits for", number: true, sort: (w) => w.waitMs, cell: (w) => millis(w.waitMs) },
                { key: "waiter", title: "Waiting transaction", cell: (w) => <Tx id={w.waiter} mode={w.waiterMode} /> },
                {
                  key: "holder",
                  title: "Behind",
                  cell: (w) => (w.holder ? <Tx id={w.holder} mode={w.holderMode} note={w.holderWaits ? "waits too" : "holds the lock"} /> : "not in this snapshot"),
                },
                { key: "op", title: "Operation", cell: (w) => w.operation },
                { key: "table", title: "Table", sort: (w) => w.table, cell: (w) => `${w.table}, fragment ${w.fragment}` },
                { key: "node", title: "Data node", number: true, cell: (w) => w.node },
              ]}
            />
          </Card>
          <Card title="Open transactions" note="RonDB reports how long a transaction has been inactive, not its age.">
            <Table
              rows={d.transactions}
              id={(t) => `${t.node}-${t.id}`}
              initial="inactive"
              limit={50}
              search={(t) => `${t.id} ${t.client} ${t.state}`}
              searchLabel="Filter by id, client or state"
              empty="No transaction is open."
              columns={[
                { key: "id", title: "Transaction", cell: (t) => <code>{t.id}</code> },
                { key: "client", title: "Client", sort: (t) => t.client, cell: (t) => t.client },
                { key: "state", title: "State", sort: (t) => t.state, cell: (t) => t.state },
                { key: "inactive", title: "Inactive for", number: true, sort: (t) => t.inactive, cell: (t) => duration(t.inactive) },
                { key: "operations", title: "Operations", number: true, sort: (t) => t.operations, cell: (t) => num(t.operations) },
                { key: "locks", title: "Locks", number: true, sort: (t) => t.locks, cell: (t) => (t.locks ? `${num(t.locks)}${t.waiting ? ", waits" : ""}` : "–") },
                { key: "node", title: "Coordinator node", number: true, sort: (t) => t.node, cell: (t) => t.node },
              ]}
            />
          </Card>
        </>
      )}
    </Frame>
  );
}

const modes: Record<string, string> = { X: "exclusive", S: "shared" };

const Tx = ({ id, mode, note }: { id: string; mode: string; note?: string }) => (
  <>
    <code>{id}</code>{" "}
    <span className="note">
      {modes[mode] ?? mode}
      {note && `, ${note}`}
    </span>
  </>
);
