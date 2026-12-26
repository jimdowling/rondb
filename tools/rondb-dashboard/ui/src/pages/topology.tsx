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

import { type DataNode, type Link, type Tier, type TierServer, type Topology, useApi } from "../api";
import { Frame } from "../app";
import { Card, type Column, Empty, Status, Table } from "../components";
import { bytes, duration } from "../format";

export function TopologyPage() {
  const { data, error } = useApi<Topology>("topology");
  return (
    <Frame title="Topology" text="Every server of the cluster, and the links between the data nodes." data={data} error={error}>
      {(d) => (
        <>
          <div className="map">
            <div className="tier clients">
              <TierBox title="MySQL servers" tier={d.mysql} />
              <TierBox title="REST servers" tier={d.rest} />
              {d.lakeSync.configured && <TierBox title="lakeSync servers" tier={d.lakeSync} />}
              {d.others.length > 0 && (
                <section className="box">
                  <header>
                    <h2>Other clients</h2>
                  </header>
                  <div className="members">
                    {d.others.map((o) => (
                      <div key={o.nodeIds.join()} className="member">
                        <b>{o.process || "unnamed client"}</b>
                        <span className="sub">{o.host}</span>
                        <span className="sub">
                          {ids(o.nodeIds)}, {o.version}
                        </span>
                      </div>
                    ))}
                  </div>
                </section>
              )}
            </div>
            <div className="wire" />
            <div className="groups">
              {d.nodeGroups.map((g) => (
                <section key={g.id} className="box">
                  <header>
                    <h2>Node group {g.id}</h2>
                    <span className={g.started < g.expected ? "short" : ""}>
                      {g.started} of {g.expected} {g.expected === 1 ? "started, not replicated" : "replicas started"}
                    </span>
                  </header>
                  <div className="members">
                    {g.nodes.map((n) => (
                      <Node key={n.id} n={n} />
                    ))}
                  </div>
                </section>
              ))}
            </div>
            <div className="wire" />
            <TierBox title="Management servers" tier={d.management} arbitrator={d.arbitratorRunning ? d.arbitrator : 0} />
          </div>
          <Links data={d} />
        </>
      )}
    </Frame>
  );
}

const ids = (l: number[]) => (l.length === 1 ? `node id ${l[0]}` : `node ids ${l.join(", ")}`);

function Node({ n }: { n: DataNode }) {
  return (
    <div className={`member ${n.state}`}>
      <b>{n.name}</b>
      <Status value={n.state} label={n.state === "starting" && n.phase ? `Starting, phase ${n.phase}` : undefined} />
      <span className="sub">
        node id {n.id}
        {n.address && `, ${n.address}`}
      </span>
      {n.state === "up" && (
        <span className="sub">
          {n.version}
          {n.uptime > 0 && `, up ${duration(n.uptime)}`}
        </span>
      )}
      {n.president && (
        <span className="tags">
          <span className="tag">President</span>
        </span>
      )}
    </div>
  );
}

function TierBox({ title, tier, arbitrator = 0 }: { title: string; tier: Tier; arbitrator?: number }) {
  return (
    <section className="box">
      <header>
        <h2>{title}</h2>
        {tier.configured && (
          <span className={tier.ready < tier.expected ? "short" : ""}>
            {tier.ready} of {tier.expected} ready
          </span>
        )}
      </header>
      {!tier.configured ? (
        <Empty>The dashboard is not connected to them.</Empty>
      ) : tier.servers.length === 0 ? (
        <Empty>None was found.</Empty>
      ) : (
        <div className="members">
          {tier.servers.map((s) => (
            <Server key={s.name} s={s} arbitrator={s.nodeIds.includes(arbitrator)} />
          ))}
        </div>
      )}
    </section>
  );
}

function Server({ s, arbitrator }: { s: TierServer; arbitrator: boolean }) {
  return (
    <div className={`member ${s.state}`}>
      <b>{s.name}</b>
      <Status value={s.state} />
      {s.detail && <span>{s.detail}</span>}
      <span className="sub">{s.address}</span>
      {s.nodeIds.length > 0 && <span className="sub">{ids(s.nodeIds)}</span>}
      {s.version && (
        <span className="sub">
          {s.version}
          {s.uptime > 0 && `, up ${duration(s.uptime)}`}
        </span>
      )}
      {arbitrator && (
        <span className="tags">
          <span className="tag key" title="Decides which data nodes go on when the network between them breaks">
            Arbitrator
          </span>
        </span>
      )}
    </div>
  );
}

function Links({ data }: { data: Topology }) {
  const names = new Map<number, string>();
  for (const g of data.nodeGroups) for (const n of g.nodes) names.set(n.id, n.name);
  for (const s of data.management.servers) for (const id of s.nodeIds) names.set(id, s.name);
  const name = (id: number) => names.get(id) ?? `node ${id}`;
  const columns: Column<Link>[] = [
    { key: "from", title: "From", sort: (l) => name(l.from), cell: (l) => name(l.from) },
    { key: "to", title: "To", sort: (l) => name(l.to), cell: (l) => name(l.to) },
    { key: "state", title: "State", sort: (l) => l.state, cell: (l) => <Status value={l.state} /> },
    { key: "rate", title: "Sends per second", number: true, sort: (l) => l.sendRate ?? -1, cell: (l) => bytes(l.sendRate) },
    { key: "overloaded", title: "Overloaded", sort: (l) => Number(l.overloaded), cell: (l) => (l.overloaded ? <Status value="warning" label="Yes" /> : "No") },
    {
      key: "reconnects",
      title: "Reconnects",
      hint: "Since the start of the sending node",
      number: true,
      sort: (l) => l.reconnects,
      cell: (l) => l.reconnects,
    },
    { key: "encrypted", title: "Encrypted", sort: (l) => Number(l.encrypted), cell: (l) => (l.encrypted ? "Yes" : "No") },
  ];
  return (
    <Card title="Links of the data nodes" note="To each other and to the management servers, as each node reports its own end.">
      <Table rows={data.links} columns={columns} id={(l) => `${l.from}-${l.to}`} empty="No recent values." limit={30} />
    </Card>
  );
}
