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
import { type Finding, type Overview, type Ready, useApi } from "../api";
import { Frame, Range } from "../app";
import { Chart } from "../chart";
import { Card, Empty, Meter, Pips, Status } from "../components";
import { ago, bytes, percent, plural } from "../format";

const explain = {
  healthy: "All expected servers are ready.",
  degraded: "The cluster serves data, with the problems below.",
  down: "Part of the data cannot be served.",
  unknown: "There is no recent answer from the cluster.",
};

const operations = [
  { key: "reads", label: "Reads" },
  { key: "writes", label: "Writes" },
];
const transactions = [
  { key: "commits", label: "Commits" },
  { key: "aborts", label: "Aborts" },
  { key: "scans", label: "Scans" },
];
const rest = [
  { key: "rest.requests", label: "Requests" },
  { key: "rest.errors", label: "Errors" },
];

export function OverviewPage() {
  const [minutes, setMinutes] = useState(60);
  const { data, error } = useApi<Overview>(`overview?minutes=${minutes}`);
  return (
    <Frame title="Overview" text="Is the cluster healthy, and how busy is it?" data={data} error={error} side={<Range value={minutes} onChange={setMinutes} />}>
      {(d) => (
        <>
          <section className="verdict" aria-label="State of the cluster">
            <div className="word">
              <Status value={d.verdict} />
              <p>{explain[d.verdict]}</p>
            </div>
            <div className="services">
              <Service
                title="Data nodes"
                href="nodes"
                value={d.dataNodes}
                sub={`${plural(d.nodeGroups, "node group")}, ${d.replicas === 1 ? "not replicated" : `${d.replicas} replicas`}`}
              />
              <Service title="Management servers" href="topology" value={d.management} />
              <Service title="MySQL servers" href="mysql" value={d.mysql} />
              <Service title="REST servers" href="rest" value={d.rest} />
              {d.lakeSync.configured && <Service title="lakeSync servers" href="sync" value={d.lakeSync} />}
            </div>
          </section>
          {d.findings.length > 0 && (
            <Card title="What needs attention">
              <Findings list={d.findings} />
            </Card>
          )}
          <div className="grid">
            <Chart title="Reads and writes per second" note="Counted once per operation by the transaction coordinators." series={d.series} lines={operations} />
            <Chart
              title="Transactions and scans per second"
              note="Aborts include ordinary rollbacks, so an idle cluster has some too."
              series={d.series}
              lines={transactions}
            />
            {d.rest.configured && <Chart title="REST requests per second" note="Without health checks." series={d.series} lines={rest} />}
            <Card title="Data memory">
              {d.memory.length === 0 ? (
                <Empty>No recent values.</Empty>
              ) : (
                <ul className="uses">
                  {d.memory.map((m) => (
                    <li key={m.node}>
                      <span>{m.node}</span>
                      <span>
                        {percent((100 * m.used) / m.total)} <small>of {bytes(m.total)}</small>
                      </span>
                      <Meter used={m.used} total={m.total} label={`Data memory of ${m.node}`} />
                    </li>
                  ))}
                </ul>
              )}
            </Card>
          </div>
        </>
      )}
    </Frame>
  );
}

function Service({ title, href, value, sub }: { title: string; href: string; value: Ready; sub?: string }) {
  if (!value.configured) {
    return (
      <a href="#/topology">
        {title}
        <span className="sub">The dashboard is not connected to them.</span>
      </a>
    );
  }
  return (
    <a href={`#/${href}`}>
      {title}
      <strong>
        {value.stale ? "?" : value.ready}
        <small> of {value.expected} ready</small>
      </strong>
      <Pips value={value} />
      {sub && <span className="sub">{sub}</span>}
    </a>
  );
}

export function Findings({ list }: { list: Finding[] }) {
  return (
    <ul className="findings">
      {list.map((f) => (
        <li key={f.rule + f.subject}>
          <Status value={f.severity} />
          <div>
            <a href={`#/${f.page}`}>
              <b>{f.title}</b>
            </a>
            <p>{f.action}</p>
          </div>
          <div className="fact">
            <b>{f.value}</b>
            {f.limit && `${f.limit}, `}since {ago(f.since).replace(" ago", "")}
          </div>
        </li>
      ))}
    </ul>
  );
}
