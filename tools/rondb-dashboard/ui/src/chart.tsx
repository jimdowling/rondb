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

import { type ReactNode, useEffect, useMemo, useRef, useState } from "react";
import uPlot from "uplot";
import "uplot/dist/uPlot.min.css";
import type { Series } from "./api";
import { Card, Empty } from "./components";
import { clock, num } from "./format";

/** In this order. Checked for colour blindness; red-orange is kept for critical states. */
export const palette = ["#2a5fd0", "#d07a00", "#7a3fc4", "#0b8a68"];

export interface Line {
  key: string;
  label: string;
}

const INK = "#161616";
const MUTED = "#5c5c57";
const GRID = "#e4e4de";

export function Chart({
  title,
  note,
  series,
  lines,
  format = num,
  axis = format,
  empty = "No samples yet. The first rates appear after two samples, about 20 seconds.",
  max,
  limit,
  height = 170,
  tools,
}: {
  title: string;
  note?: string;
  series: Series | undefined;
  lines: Line[];
  format?: (v: number | null | undefined) => string;
  /** Shorter form for the scale. */
  axis?: (v: number) => string;
  empty?: string;
  /** Fixed top of the scale, such as 100 for percent. */
  max?: number;
  limit?: { value: number; label: string };
  height?: number;
  tools?: ReactNode;
}) {
  const [table, setTable] = useState(false);
  // More lines than colours cannot be told apart.
  const used = useMemo(() => lines.filter((l) => series?.values[l.key]).slice(0, palette.length), [lines, series]);
  const hidden = lines.filter((l) => series?.values[l.key]).length - used.length;
  const last = (key: string) => series?.values[key]?.at(-1) ?? null;
  return (
    <Card
      title={title}
      note={hidden > 0 ? `${note ? `${note} ` : ""}${hidden} more not drawn, see the table.` : note}
      className="chart"
      actions={
        <>
          {tools}
          <button type="button" className="quiet" aria-pressed={table} onClick={() => setTable(!table)}>
            {table ? "Chart" : "Table"}
          </button>
        </>
      }
    >
      {!series || used.length === 0 ? (
        <Empty>{empty}</Empty>
      ) : table ? (
        <SeriesTable series={series} lines={lines} format={format} />
      ) : (
        <>
          <ul className="legend">
            {used.map((l, i) => (
              <li key={l.key}>
                <i style={{ background: palette[i] }} />
                {l.label} <b>{format(last(l.key))}</b>
              </li>
            ))}
          </ul>
          <Plot series={series} lines={used} format={format} axis={axis} max={max} limit={limit} height={height} title={title} />
        </>
      )}
    </Card>
  );
}

function SeriesTable({ series, lines, format }: { series: Series; lines: Line[]; format: (v: number | null) => string }) {
  const shown = lines.filter((l) => series.values[l.key]);
  const rows = series.times.map((t, i) => ({ t, i })).reverse();
  return (
    <div className="scroll short" tabIndex={0} role="region" aria-label="Values">
      <table>
        <thead>
          <tr>
            <th>Time</th>
            {shown.map((l) => (
              <th key={l.key} className="n">
                {l.label}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map(({ t, i }) => (
            <tr key={t}>
              <td>{clock(t * 1000)}</td>
              {shown.map((l) => (
                <td key={l.key} className="n">
                  {format(series.values[l.key]?.[i] ?? null)}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

function Plot({
  series,
  lines,
  format,
  axis: scale,
  max,
  limit,
  height,
  title,
}: {
  series: Series;
  lines: Line[];
  format: (v: number | null | undefined) => string;
  axis: (v: number) => string;
  max?: number;
  limit?: { value: number; label: string };
  height: number;
  title: string;
}) {
  const box = useRef<HTMLDivElement>(null);
  const plot = useRef<uPlot | null>(null);
  const [at, setAt] = useState<{ index: number; left: number } | null>(null);
  const data = useMemo<uPlot.AlignedData>(() => [series.times, ...lines.map((l) => series.values[l.key] ?? [])], [series, lines]);
  const shape = `${lines.map((l) => l.key).join()}|${max}|${limit?.value}|${height}`;

  // biome-ignore lint: a new plot only when its shape changes, new data goes through setData
  useEffect(() => {
    const el = box.current;
    if (!el) return;
    const font = "12px 'Roboto Variable', sans-serif";
    const axis = { stroke: MUTED, font, grid: { stroke: GRID, width: 1 }, ticks: { show: false } };
    const u = new uPlot(
      {
        width: el.clientWidth || 400,
        height,
        legend: { show: false },
        cursor: { y: false, drag: { x: false, y: false }, points: { size: 9, width: 2, stroke: "#fff", fill: (_, i) => palette[i - 1] ?? INK } },
        scales: { y: { range: (_, __, top) => [0, max ?? Math.max((limit?.value ?? 0) * 1.05, (top || 1) * 1.1)] } },
        axes: [
          { ...axis, grid: { show: false }, values: (_, v) => v.map((t) => clock(t * 1000).slice(0, 5)), space: 70, size: 26 },
          { ...axis, values: (_, v) => v.map((x) => scale(x)), size: 58 },
        ],
        series: [{}, ...lines.map((_, i) => ({ stroke: palette[i], width: 2, points: { show: false }, spanGaps: false }))],
        hooks: {
          setCursor: [
            (p) => {
              const index = p.cursor.idx;
              setAt(index == null || (p.cursor.left ?? -1) < 0 ? null : { index, left: (p.cursor.left ?? 0) + p.bbox.left / devicePixelRatio });
            },
          ],
          drawAxes: [
            (p) => {
              if (!limit) return;
              const y = p.valToPos(limit.value, "y", true);
              const c = p.ctx;
              const r = devicePixelRatio;
              c.save();
              c.strokeStyle = MUTED;
              c.fillStyle = MUTED;
              c.lineWidth = 1.5 * r;
              c.setLineDash([6 * r, 4 * r]);
              c.beginPath();
              c.moveTo(p.bbox.left, y);
              c.lineTo(p.bbox.left + p.bbox.width, y);
              c.stroke();
              c.font = `${11 * r}px 'Roboto Variable', sans-serif`;
              c.textAlign = "right";
              c.textBaseline = "bottom";
              c.fillText(limit.label, p.bbox.left + p.bbox.width, y - 4 * r);
              c.restore();
            },
          ],
        },
      },
      data,
      el,
    );
    plot.current = u;
    const watch = new ResizeObserver(() => el.clientWidth > 0 && u.setSize({ width: el.clientWidth, height }));
    watch.observe(el);
    return () => {
      watch.disconnect();
      u.destroy();
      plot.current = null;
    };
  }, [shape]);

  useEffect(() => plot.current?.setData(data), [data]);

  const move = (step: number) => {
    const n = series.times.length;
    const i = Math.min(n - 1, Math.max(0, (at?.index ?? n) + step));
    plot.current?.setCursor({ left: plot.current.valToPos(series.times[i] ?? 0, "x"), top: 10 });
  };
  const width = box.current?.clientWidth ?? 0;
  return (
    <div
      className="plot"
      role="img"
      aria-label={`${title}. Arrow keys read the values, the Table button lists them.`}
      tabIndex={0}
      onKeyDown={(e) => {
        const step = { ArrowLeft: -1, ArrowRight: 1, PageUp: -12, PageDown: 12 }[e.key];
        if (step) {
          e.preventDefault();
          move(step);
        }
      }}
      onBlur={() => setAt(null)}
    >
      <div ref={box} style={{ height }} />
      {at && series.times[at.index] !== undefined && (
        <div className="tip" role="status" style={at.left > width / 2 ? { right: width - at.left + 12 } : { left: at.left + 12 }}>
          <b>{clock((series.times[at.index] ?? 0) * 1000)}</b>
          {lines.map((l, i) => (
            <span key={l.key}>
              <i style={{ background: palette[i] }} />
              {l.label}
              <em>{format(series.values[l.key]?.[at.index] ?? null)}</em>
            </span>
          ))}
        </div>
      )}
    </div>
  );
}
