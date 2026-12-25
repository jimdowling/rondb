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
import { type NodeDetail, type Nodes, useApi } from "../api";
import { Frame, Range } from "../app";
import { Chart } from "../chart";
import { Card, Empty, Meter, Status } from "../components";
import { bytes, duration, percent, plural } from "../format";

const REDO_LIMIT = 75;

export function NodesPage() {
  const [minutes, setMinutes] = useState(60);
  const { data, error } = useApi<Nodes>(`nodes?minutes=${minutes}`);
  const [picked, setPicked] = useState<number | null>(null);
  const lines = useMemo(() => {
    const of = (prefix: string, suffix = "") => (data?.nodes ?? []).map((n) => ({ key: `${prefix}.${n.id}${suffix}`, label: n.name }));
    return { cpu: of("cpu", ".busiest"), memory: of("mem"), redo: of("redo"), reads: of("node", ".reads") };
  }, [data?.nodes.map((n) => n.id + n.name).join()]);
  return (
    <Frame title="Data nodes" text="Memory, CPU and logs of the nodes that hold the data." data={data} error={error} side={<Range value={minutes} onChange={setMinutes} />}>
      {(d) => {
        const node = d.nodes.find((n) => n.id === picked) ?? d.nodes[0];
        return (
          <>
            <div className="grid">
              <Chart title="CPU of the busiest thread" note="One full thread can slow down a node while the others are idle." series={d.series} lines={lines.cpu} format={percent} max={100} />
              <Chart title="Data memory used" series={d.series} lines={lines.memory} format={percent} max={100} limit={{ value: 85, label: "85%" }} />
              <Chart title="REDO log used" note="The fullest part of each node." series={d.series} lines={lines.redo} format={percent} max={100} limit={{ value: REDO_LIMIT, label: `${REDO_LIMIT}%` }} />
              <Chart title="Reads per second by coordinator" series={d.series} lines={lines.reads} />
            </div>
            {node && (
              <Card
                title={node.name}
                note={`Node group ${node.group}, node id ${node.id}${node.address ? `, ${node.address}` : ""}`}
                actions={
                  <label>
                    <span className="note">Node </span>
                    <select value={node.id} onChange={(e) => setPicked(Number(e.target.value))}>
                      {d.nodes.map((n) => (
                        <option key={n.id} value={n.id}>
                          {n.name}
                          {n.state === "up" ? "" : ` (${n.state})`}
                        </option>
                      ))}
                    </select>
                  </label>
                }
              >
                <Detail n={node} />
              </Card>
            )}
            {d.checkpoints.length > 0 && (
              <Card title="Local checkpoint" note="Tables by the state of their last checkpoint.">
                <dl className="facts">
                  {d.checkpoints.map((c) => (
                    <div key={c.status}>
                      <dt>{c.status.toLowerCase()}</dt>
                      <dd>{plural(c.tables, "table")}</dd>
                    </div>
                  ))}
                </dl>
              </Card>
            )}
          </>
        );
      }}
    </Frame>
  );
}

const resourceNames: Record<string, string> = {
  TOTAL_GLOBAL_MEMORY: "Total",
  DATA_MEMORY: "Data memory",
  DISK_PAGE_BUFFER: "Disk page buffer",
  TRANSACTION_MEMORY: "Transactions",
  SCHEMA_MEMORY: "Schema",
  REPLICATION_MEMORY: "Replication",
  TRANSPORTER_BUFFERS: "Send buffers",
  JOBBUFFER: "Job buffers",
  QUERY_MEMORY: "Queries",
  FILE_BUFFERS: "REDO buffers",
  BACKUP_SCHEMA_MEMORY: "Backup schema",
  SCHEMA_TRANS_MEMORY: "Schema transactions",
  DISK_RECORDS: "Disk records",
};

function Detail({ n }: { n: NodeDetail }) {
  return (
    <>
      <dl className="facts">
          <Fact name="State">
            <Status value={n.state} label={n.state === "starting" && n.phase ? `Starting, phase ${n.phase}` : undefined} />
          </Fact>
          <Fact name="Up for">{n.uptime ? duration(n.uptime) : "–"}</Fact>
          <Fact name="Version">{n.version || "–"}</Fact>
          {n.diskPages && (
            <Fact name="Disk pages found in memory" hint="Since the start of the node">
              {percent(n.diskPages.hitRatio)}
            </Fact>
          )}
          {n.restart && n.state !== "up" && (
            <Fact name="Restart">
              {n.restart.status}
              {n.restart.seconds > 0 && `, ${duration(n.restart.seconds)}`}
            </Fact>
          )}
      </dl>
      <div className="columns">
      <div>
        <h3>CPU by thread, last second</h3>
        {n.threads.length === 0 ? (
          <Empty>No recent values.</Empty>
        ) : (
          <ul className="threads">
            {n.threads.map((t) => (
              <li key={t.number}>
                <span>
                  {t.number} {t.name}
                </span>
                <Meter used={t.user + t.system} total={100} label={`CPU of thread ${t.number}`} />
                <span className="n">{percent(t.user + t.system)}</span>
              </li>
            ))}
          </ul>
        )}
      </div>
      <div>
        <h3>Memory by use</h3>
        <Uses
          list={n.resources
            .filter((r) => r.used > 0)
            .map((r) => ({ name: resourceNames[r.name] ?? r.name, used: r.used, total: r.max }))}
          warn={101}
        />
      </div>
      <div>
        <h3>Logs on disk</h3>
        <Uses list={[...n.redo.map((r) => ({ ...r, name: `REDO ${r.name.toLowerCase()}` })), ...n.undo.map((u) => ({ ...u, name: "UNDO" }))]} warn={REDO_LIMIT} />
      </div>
      </div>
    </>
  );
}

function Fact({ name, hint, children }: { name: string; hint?: string; children: React.ReactNode }) {
  return (
    <div title={hint}>
      <dt>{name}</dt>
      <dd>{children}</dd>
    </div>
  );
}

function Uses({ list, warn }: { list: { name: string; used: number; total: number }[]; warn: number }) {
  if (list.length === 0) return <Empty>No recent values.</Empty>;
  return (
    <ul className="uses">
      {list.map((u) => (
        <li key={u.name}>
          <span>{u.name}</span>
          <span>
            {bytes(u.used)} <small>{u.total > 0 ? `of ${bytes(u.total)}` : "no own limit"}</small>
          </span>
          {u.total > 0 && <Meter used={u.used} total={u.total} warn={warn} bad={warn === 101 ? 101 : 95} label={u.name} />}
        </li>
      ))}
    </ul>
  );
}
