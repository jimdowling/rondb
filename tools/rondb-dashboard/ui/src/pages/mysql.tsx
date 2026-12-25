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

import { useMemo, useState } from "react";
import { type MySQL, type Statement, useApi } from "../api";
import { Frame, Range } from "../app";
import { Chart } from "../chart";
import { Card, type Column, Status, Table } from "../components";
import { ago, dateTime, duration, millis, num } from "../format";

export function MySQLPage() {
  const [minutes, setMinutes] = useState(60);
  const [server, setServer] = useState("");
  const { data, error } = useApi<MySQL>(`mysql?minutes=${minutes}&server=${encodeURIComponent(server)}`);
  const names = data?.servers.map((s) => s.name).join() ?? "";
  const lines = useMemo(() => {
    const of = (what: string) => names.split(",").map((n) => ({ key: `${n}.${what}`, label: n }));
    return { questions: of("questions"), connections: of("connections") };
  }, [names]);
  return (
    <Frame title="MySQL servers" text="The SQL servers and the statements that take their time." data={data} error={error} side={<Range value={minutes} onChange={setMinutes} />}>
      {(d) => (
        <>
          <Card title="Servers">
            <Table
              rows={d.servers}
              id={(s) => s.name}
              empty="None was found."
              columns={[
                { key: "name", title: "Server", sort: (s) => s.name, cell: (s) => <b>{s.name}</b> },
                { key: "state", title: "State", sort: (s) => s.state, cell: (s) => <Status value={s.state} /> },
                { key: "version", title: "Version", cell: (s) => s.version || "–" },
                { key: "uptime", title: "Up for", number: true, sort: (s) => s.uptime, cell: (s) => (s.uptime ? duration(s.uptime) : "–") },
                { key: "connections", title: "Connections", number: true, sort: (s) => s.connections ?? -1, cell: (s) => num(s.connections) },
                { key: "running", title: "Running", hint: "Threads that execute a statement now", number: true, sort: (s) => s.running ?? -1, cell: (s) => num(s.running) },
                {
                  key: "since",
                  title: "Statements counted since",
                  cell: (s) => s.statements || (s.since ? ago(s.since) : "–"),
                },
              ]}
            />
          </Card>
          <div className="grid">
            <Chart title="Statements per second" series={d.series} lines={lines.questions} />
            <Chart title="Connections" series={d.series} lines={lines.connections} />
          </div>
          <Statements data={d} server={server} setServer={setServer} />
        </>
      )}
    </Frame>
  );
}

const columns: Column<Statement>[] = [
  { key: "text", title: "Statement", cell: (s) => <span className="sql">{s.text}</span> },
  { key: "schema", title: "Database", sort: (s) => s.schema, cell: (s) => s.schema || "–" },
  { key: "total", title: "Total time", number: true, sort: (s) => s.totalMs, cell: (s) => millis(s.totalMs) },
  { key: "count", title: "Calls", number: true, sort: (s) => s.count, cell: (s) => num(s.count) },
  { key: "mean", title: "Mean", number: true, sort: (s) => s.meanMs, cell: (s) => millis(s.meanMs) },
  { key: "max", title: "Maximum", number: true, sort: (s) => s.maxMs, cell: (s) => millis(s.maxMs) },
  {
    key: "examined",
    title: "Examined per row returned",
    hint: "A high number often means a missing index",
    number: true,
    sort: (s) => (s.sent ? s.examined / s.sent : 0),
    cell: (s) => (s.sent ? num(s.examined / s.sent) : "–"),
  },
  { key: "errors", title: "Errors", number: true, sort: (s) => s.errors, cell: (s) => num(s.errors) },
];

function Statements({ data, server, setServer }: { data: MySQL; server: string; setServer: (s: string) => void }) {
  const dropped = data.servers.reduce((n, s) => n + s.dropped, 0);
  return (
    <Card
      title="Statements"
      note={`Values are replaced by ?. Counted since each server started or was reset, so not for the time range above.${
        dropped > 0 ? ` ${num(dropped)} calls are not included, because the statement table of a server is full.` : ""
      }`}
    >
      <Table
        rows={data.statements}
        columns={columns}
        id={(s) => s.schema + s.digest}
        initial="total"
        limit={25}
        search={(s) => `${s.schema} ${s.text}`}
        searchLabel="Filter by text or database"
        empty="No server supplies statements."
        tools={
          <select aria-label="Server" value={server} onChange={(e) => setServer(e.target.value)}>
            <option value="">All servers</option>
            {data.servers.map((s) => (
              <option key={s.name}>{s.name}</option>
            ))}
          </select>
        }
        detail={(s) => (
          <>
            <pre>{s.text}</pre>
            <dl className="facts">
              <Fact name="Rows examined" value={num(s.examined)} />
              <Fact name="Rows returned" value={num(s.sent)} />
              <Fact name="Rows changed" value={num(s.affected)} />
              <Fact name="First seen" value={dateTime(s.first)} />
              <Fact name="Last seen" value={dateTime(s.last)} />
              <Fact name="Servers" value={s.servers.join(", ")} />
            </dl>
          </>
        )}
      />
    </Card>
  );
}

const Fact = ({ name, value }: { name: string; value: string }) => (
  <div>
    <dt>{name}</dt>
    <dd>{value}</dd>
  </div>
);
