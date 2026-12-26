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


import { useState } from "react";
import { type Severity, type State, type TTL, type TTLTable, useApi } from "../api";
import { Frame } from "../app";
import { Chart } from "../chart";
import { Card, Choice, type Column, Empty, Status, Table } from "../components";
import { ago, counted, dateTime, duration, NONE, num } from "../format";

const ranges = [
  { value: 60, label: "1 hour" },
  { value: 1440, label: "24 hours" },
];

const states: Record<string, [State | Severity, string]> = {
  running: ["up", "Removes rows"],
  outside_window: ["info", "Waits for its hours"],
  paused: ["up", "No table to clean"],
  disabled: ["unused", "Turned off"],
  stopped: ["down", "Stopped"],
  error: ["down", "Failed"],
};

const name = (t: TTLTable) => `${t.database}.${t.table}`;

const columns = (d: TTL): Column<TTLTable>[] => [
  { key: "name", title: "Table", sort: name, cell: name },
  { key: "ttl", title: "Rows live for", number: true, sort: (t) => t.ttl, cell: (t) => duration(t.ttl) },
  { key: "m5", title: "Rows removed, 5 min", number: true, sort: (t) => t.removed.minutes5, cell: (t) => counted(t.removed.minutes5, d.since, 5) },
  { key: "hour", title: "1 hour", number: true, sort: (t) => t.removed.hour, cell: (t) => counted(t.removed.hour, d.since, 60) },
  { key: "day", title: "24 hours", number: true, sort: (t) => t.removed.day, cell: (t) => counted(t.removed.day, d.since, 1440) },
  { key: "total", title: "Total", hint: "What the REST servers have counted since they started", number: true, sort: (t) => t.total, cell: (t) => num(t.total) },
  { key: "last", title: "Last scan", hint: "When a server last looked for expired rows in the table", number: true, sort: (t) => t.last ?? "", cell: (t) => (t.last ? ago(t.last) : NONE) },
];

export function TTLPage() {
  const [minutes, setMinutes] = useState(60);
  const [table, setTable] = useState("");
  const [database, only] = table ? (JSON.parse(table) as [string, string]) : ["", ""];
  const { data, error } = useApi<TTL>(
    `ttl?minutes=${minutes}${table ? `&database=${encodeURIComponent(database)}&table=${encodeURIComponent(only)}` : ""}`,
  );
  return (
    <Frame
      title="TTL clean-up"
      text="How many expired rows do the REST servers remove?"
      data={data}
      error={error}
      side={<Choice label="Time range of the chart" value={minutes} options={ranges} onChange={setMinutes} />}
    >
      {(d) => (
        <>
          <Card title="Rows removed" note={d.since ? `Counted since ${dateTime(d.since)}. * marks a time that is not covered in full.` : undefined}>
            <dl className="facts">
              {(
                [
                  ["Last 5 minutes", d.removed.minutes5, 5],
                  ["Last hour", d.removed.hour, 60],
                  ["Last 24 hours", d.removed.day, 1440],
                ] as const
              ).map(([title, rows, m]) => (
                <div key={title}>
                  <dt>{title}</dt>
                  <dd>{d.since ? counted(rows, d.since, m) : NONE}</dd>
                </div>
              ))}
            </dl>
          </Card>
          <Card title="Tables with a TTL" note="Queries do not see a row once it has expired. It takes memory until it is removed.">
            <Table rows={d.tables} columns={columns(d)} id={name} initial="hour" search={name} searchLabel="Find a table" limit={50} empty={d.since ? "No table has a TTL." : "No REST server tells which tables have a TTL."} />
          </Card>
          <div className="grid">
            <Chart
              title={`Rows removed per ${d.step === 60 ? "minute" : "15 minutes"}`}
              series={d.series}
              lines={[{ key: "rows", label: d.table || "All tables" }]}
              empty={`The first value appears after ${d.step === 60 ? "a minute" : "15 minutes"}.`}
              tools={
                <select aria-label="Table" value={table} onChange={(e) => setTable(e.target.value)}>
                  <option value="">All tables</option>
                  {d.tables.map((t) => (
                    <option key={name(t)} value={JSON.stringify([t.database, t.table])}>
                      {name(t)}
                    </option>
                  ))}
                </select>
              }
            />
            <Card title="REST servers" note="They share the work. Each can have hours of the day in which it removes rows.">
              {d.servers.length === 0 ? (
                <Empty>None was found.</Empty>
              ) : (
                <Table
                  rows={d.servers}
                  id={(s) => s.name}
                  columns={[
                    { key: "name", title: "Server", sort: (s) => s.name, cell: (s) => <b>{s.name}</b> },
                    {
                      key: "state",
                      title: "State",
                      cell: (s) => {
                        const [tone, label] = states[s.state] ?? ["unknown", "Not known"];
                        return (
                          <>
                            <Status value={tone} label={label} />
                            {s.error && <span className="sub"> {s.error}</span>}
                          </>
                        );
                      },
                    },
                    { key: "window", title: "Hours (UTC)", cell: (s) => (s.error ? NONE : s.window || "always") },
                  ]}
                />
              )}
            </Card>
          </div>
        </>
      )}
    </Frame>
  );
}
