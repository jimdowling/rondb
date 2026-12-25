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

import { useEffect, useMemo, useRef, useState } from "react";
import { type Heatmap, type HeatRow, useApi } from "../api";
import { Frame, Range } from "../app";
import { Card, Choice, Empty, Table } from "../components";
import { clock, num } from "../format";

const ranges = [
  { value: 60, label: "1 h" },
  { value: 180, label: "3 h" },
  { value: 360, label: "6 h" },
];
const metrics = [
  { value: "", label: "All" },
  { value: "reads", label: "Reads" },
  { value: "writes", label: "Writes" },
  { value: "scans", label: "Scans" },
];

export function HeatmapPage() {
  const [minutes, setMinutes] = useState(60);
  const [metric, setMetric] = useState("");
  const [table, setTable] = useState("");
  const [list, setList] = useState(false);
  const { data, error } = useApi<Heatmap>(`heatmap?minutes=${minutes}&metric=${metric}&table=${encodeURIComponent(table)}`, 30_000);
  return (
    <Frame
      title="Fragment heatmap"
      text="Which partition on which node takes the load, over time."
      data={data}
      error={error}
      side={<Range value={minutes} onChange={setMinutes} options={ranges} />}
    >
      {(d) => (
        <Card
          title="Operations per second"
          note={`One row per replica of a fragment, grouped by table; indexes count for their table. A bright row next to dark ones means that many requests use one partition. RonDB does not report which key, and does not count here what its query threads read. The fragments of a fully replicated table are copies of its partitions.${
            d.hidden > 0 ? ` ${d.hidden} rows with less load are not shown.` : ""
          }`}
          actions={
            <button type="button" className="quiet" aria-pressed={list} onClick={() => setList(!list)}>
              {list ? "Heatmap" : "Table"}
            </button>
          }
        >
          <div className="tools">
            <select aria-label="Table" value={table} onChange={(e) => setTable(e.target.value)}>
              <option value="">All tables</option>
              {d.tables.map((t) => (
                <option key={t}>{t}</option>
              ))}
            </select>
            <Choice label="Operations" value={metric} options={metrics} onChange={setMetric} />
          </div>
          {d.rows.length === 0 ? (
            <Empty>No load in this time range. The first rates appear after two samples, about two minutes.</Empty>
          ) : list ? (
            <Table
              rows={d.rows}
              id={(r) => `${r.table}-${r.fragment}-${r.node}`}
              initial="mean"
              limit={50}
              columns={[
                { key: "table", title: "Table", sort: (r) => r.table, cell: (r) => r.table },
                { key: "fragment", title: "Fragment", number: true, sort: (r) => r.fragment, cell: fragment },
                { key: "node", title: "Data node", number: true, sort: (r) => r.node, cell: (r) => (r.node < 0 ? "–" : r.node) },
                { key: "mean", title: "Mean per second", number: true, sort: (r) => r.mean, cell: (r) => num(r.mean) },
                { key: "max", title: "Maximum", number: true, sort: peak, cell: (r) => num(peak(r)) },
              ]}
            />
          ) : (
            <Heat data={d} />
          )}
        </Card>
      )}
    </Frame>
  );
}

const fragment = (r: HeatRow) => (r.fragment < 0 ? "all others" : r.fragment);
const peak = (r: HeatRow) => Math.max(0, ...r.values.filter((v) => v !== null));

const stops = [
  [22, 22, 22],
  [107, 34, 0],
  [201, 74, 0],
  [254, 140, 0],
  [255, 223, 0],
] as const;

/** Black over orange to yellow, brighter with more load. The square root keeps small loads visible. */
export function heatColor(v: number, max: number): string {
  const x = Math.sqrt(Math.min(1, Math.max(0, max > 0 ? v / max : 0))) * (stops.length - 1);
  const i = Math.min(stops.length - 2, Math.floor(x));
  const [a, b] = [stops[i]!, stops[i + 1]!];
  return `rgb(${a.map((c, k) => Math.round(c + ((b[k] ?? 0) - c) * (x - i))).join()})`;
}

const GAP = 8;
const AXIS = 24;
const HEAD = 20;

function Heat({ data }: { data: Heatmap }) {
  const canvas = useRef<HTMLCanvasElement>(null);
  const [width, setWidth] = useState(0);
  const [at, setAt] = useState<{ row: number; col: number; x: number; y: number } | null>(null);
  const left = width < 500 ? 62 : 96;
  const max = useMemo(() => Math.max(0, ...data.rows.map(peak)), [data]);
  const rowHeight = data.rows.length > 80 ? 7 : data.rows.length > 40 ? 10 : 15;
  const layout = useMemo(() => {
    let y = 0;
    let table = "";
    const heads: { table: string; y: number }[] = [];
    const tops = data.rows.map((r) => {
      if (r.table !== table) {
        y += table ? GAP : 0;
        table = r.table;
        heads.push({ table, y });
        y += HEAD;
      }
      const top = y;
      y += rowHeight;
      return top;
    });
    return { tops, heads, height: y + AXIS };
  }, [data, rowHeight]);

  useEffect(() => {
    const el = canvas.current?.parentElement;
    if (!el) return;
    const w = new ResizeObserver(() => setWidth(el.clientWidth));
    w.observe(el);
    return () => w.disconnect();
  }, []);

  const n = data.times.length;
  const cell = (width - left) / Math.max(1, n);

  useEffect(() => {
    const c = canvas.current;
    const g = c?.getContext("2d");
    if (!c || !g || !width) return;
    const r = devicePixelRatio;
    c.width = width * r;
    c.height = layout.height * r;
    g.scale(r, r);
    g.clearRect(0, 0, width, layout.height);
    g.textBaseline = "middle";
    for (const h of layout.heads) {
      g.fillStyle = "#161616";
      g.font = "600 13px 'Roboto Variable', sans-serif";
      g.fillText(h.table, 0, h.y + HEAD / 2);
    }
    const every = Math.ceil(11 / rowHeight);
    data.rows.forEach((row, i) => {
      const y = layout.tops[i]!;
      if (i % every === 0) {
        g.fillStyle = "#5c5c57";
        g.font = "11px 'Roboto Variable', sans-serif";
        const label = row.fragment < 0 ? "others" : left < 90 ? `${row.fragment} · n${row.node}` : `${row.fragment} on node ${row.node}`;
        g.fillText(label, 0, y + rowHeight / 2);
      }
      row.values.forEach((v, k) => {
        g.fillStyle = v === null ? "#e4e4de" : heatColor(v, max);
        g.fillRect(left + k * cell, y, Math.ceil(cell), rowHeight - 1);
      });
    });
    g.fillStyle = "#5c5c57";
    g.font = "12px 'Roboto Variable', sans-serif";
    const step = Math.max(1, Math.ceil(n / Math.max(1, Math.floor((width - left) / 80))));
    for (let k = 0; k < n; k += step) {
      const x = left + k * cell;
      if (x + 34 < width) g.fillText(clock((data.times[k] ?? 0) * 1000).slice(0, 5), x, layout.height - AXIS / 2);
    }
  }, [data, width, layout, max, left, cell, n, rowHeight]);

  const row = at ? data.rows[at.row] : undefined;
  return (
    <div className="heat">
      <canvas
        ref={canvas}
        role="img"
        aria-label="Load per fragment over time. The Table button lists the values."
        style={{ height: layout.height }}
        onMouseMove={(e) => {
          const b = e.currentTarget.getBoundingClientRect();
          const [x, y] = [e.clientX - b.left, e.clientY - b.top];
          const r = layout.tops.findIndex((t) => y >= t && y < t + rowHeight);
          const col = Math.floor((x - left) / cell);
          setAt(r >= 0 && col >= 0 && col < n ? { row: r, col, x, y } : null);
        }}
        onMouseLeave={() => setAt(null)}
      />
      {at && row && (
        <div className="tip" style={{ top: at.y + 14, ...(at.x > width / 2 ? { right: width - at.x + 12 } : { left: at.x + 12 }) }}>
          <b>
            {row.table}, {row.fragment < 0 ? "other fragments" : `fragment ${row.fragment} on node ${row.node}`}
          </b>
          <span>
            {clock((data.times[at.col] ?? 0) * 1000)}
            <em>{row.values[at.col] === null ? "node was recovering" : `${num(row.values[at.col])} per second`}</em>
          </span>
        </div>
      )}
      <div className="scale">
        0 <i /> {num(max)} per second
      </div>
    </div>
  );
}
