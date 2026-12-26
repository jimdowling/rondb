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

export const NONE = "–";

const missing = (v: number | null | undefined): v is null | undefined => v === null || v === undefined || Number.isNaN(v);

/** 0.42, 8.5, 1,284, 12.9K, 4.2M */
export function num(v: number | null | undefined): string {
  if (missing(v)) return NONE;
  const a = Math.abs(v);
  if (a === 0) return "0";
  if (a < 0.01) return "<0.01";
  if (a < 10) return String(Number(v.toFixed(a < 1 ? 2 : 1)));
  if (a < 10_000) return Math.round(v).toLocaleString("en-US");
  for (const [size, unit] of [
    [1e12, "T"],
    [1e9, "B"],
    [1e6, "M"],
    [1e3, "K"],
  ] as const) {
    if (a >= size) return `${trim(v / size)}${unit}`;
  }
  return String(v);
}

function trim(v: number): string {
  return String(Number(v.toFixed(Math.abs(v) < 100 ? 1 : 0)));
}

export function bytes(v: number | null | undefined): string {
  if (missing(v)) return NONE;
  const units = ["B", "KiB", "MiB", "GiB", "TiB", "PiB"];
  let i = 0;
  let x = v;
  while (Math.abs(x) >= 1024 && i < units.length - 1) {
    x /= 1024;
    i++;
  }
  return `${i === 0 ? Math.round(x) : trim(x)} ${units[i]}`;
}

export function percent(v: number | null | undefined): string {
  if (missing(v)) return NONE;
  if (v > 0 && v < 1) return "<1%";
  return `${Math.round(v)}%`;
}

export function millis(v: number | null | undefined): string {
  if (missing(v)) return NONE;
  if (v === 0) return "0 ms";
  if (v < 1) return `${Math.max(1, Math.round(v * 1000))} µs`;
  if (v < 1000) return `${trim(v)} ms`;
  return duration(v / 1000);
}

export function duration(seconds: number | null | undefined): string {
  if (missing(seconds)) return NONE;
  const s = seconds;
  if (s < 60) return `${trim(s)} s`;
  const parts: [number, string][] = [
    [Math.floor(s / 86400), "d"],
    [Math.floor((s % 86400) / 3600), "h"],
    [Math.floor((s % 3600) / 60), "min"],
    [Math.floor(s % 60), "s"],
  ];
  const first = parts.findIndex(([v]) => v > 0);
  return parts
    .slice(first, first + 2)
    .filter(([v]) => v > 0)
    .map(([v, u]) => `${v} ${u}`)
    .join(" ");
}

export function ago(iso: string | null, now = Date.now()): string {
  if (!iso) return "never";
  const s = Math.max(0, (now - Date.parse(iso)) / 1000);
  return s < 5 ? "now" : `${duration(Math.round(s))} ago`;
}

export function clock(iso: string | number): string {
  return new Date(iso).toLocaleTimeString("en-GB");
}

export function dateTime(iso: string): string {
  const d = new Date(iso);
  const today = new Date().toDateString() === d.toDateString();
  return today ? clock(iso) : `${d.toLocaleDateString("en-GB", { day: "numeric", month: "short" })} ${clock(iso)}`;
}

/** The rows of a window, marked when it was not counted from its start. */
export const counted = (rows: number, since: string | null, minutes: number, now = Date.now()) =>
  since !== null && now - new Date(since).getTime() >= minutes * 60_000 ? num(rows) : `${num(rows)}*`;

export const plural = (n: number, one: string, many = `${one}s`) => `${n.toLocaleString("en-US")} ${n === 1 ? one : many}`;
