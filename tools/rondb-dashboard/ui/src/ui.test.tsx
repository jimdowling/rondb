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

import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, test, vi } from "vitest";
import { type Me, useApi } from "./api";
import { Notes, Pips, Status, Table } from "./components";
import { bytes, counted, duration, millis, num, percent } from "./format";
import { heatColor } from "./pages/heatmap";
import { NO_LIMITS, QuotasPage, readLimits } from "./pages/quotas";
import { delayLines } from "./pages/sync";

afterEach(cleanup);

test("numbers", () => {
  expect([null, 0, 0.001, 0.42, 8.55, 1284, 12_900, 4_200_000, 654e6].map(num)).toEqual(["–", "0", "<0.01", "0.42", "8.6", "1,284", "12.9K", "4.2M", "654M"]);
  expect([null, 0, 1023, 1536, 48 * 2 ** 30].map(bytes)).toEqual(["–", "0 B", "1023 B", "1.5 KiB", "48 GiB"]);
  expect([null, 0, 0.4, 88.6].map(percent)).toEqual(["–", "0%", "<1%", "89%"]);
  expect([null, 0, 0.55, 2.13, 1500, 90_000].map(millis)).toEqual(["–", "0 ms", "550 µs", "2.1 ms", "1.5 s", "1 min 30 s"]);
  expect([5, 60, 3600, 90_061].map(duration)).toEqual(["5 s", "1 min", "1 h", "1 d 1 h"]);
});

test("a state is a word and not only a colour", () => {
  render(<Status value="down" />);
  expect(screen.getByText("Down")).toBeTruthy();
});

test("pips show the missing servers", () => {
  const { container } = render(<Pips value={{ configured: true, ready: 1, expected: 3, stale: false }} />);
  expect([...container.querySelectorAll("i")].map((i) => i.className)).toEqual(["on", "off", "off"]);
});

test("a table sorts, filters and opens a row", () => {
  const rows = [
    { name: "a", n: 1 },
    { name: "b", n: 3 },
    { name: "c", n: 2 },
  ];
  render(
    <Table
      rows={rows}
      id={(r) => r.name}
      initial="n"
      search={(r) => r.name}
      detail={(r) => `detail of ${r.name}`}
      columns={[
        { key: "name", title: "Name", sort: (r) => r.name, cell: (r) => r.name },
        { key: "n", title: "N", number: true, sort: (r) => r.n, cell: (r) => r.n },
      ]}
    />,
  );
  const names = () => [...document.querySelectorAll("tbody .expand")].map((e) => e.textContent);
  expect(names()).toEqual(["b", "c", "a"]);
  fireEvent.click(screen.getByText("Name"));
  expect(names()).toEqual(["a", "b", "c"]);
  fireEvent.click(screen.getByText("c"));
  expect(screen.getByText("detail of c")).toBeTruthy();
  fireEvent.change(screen.getByRole("searchbox"), { target: { value: "B" } });
  expect(names()).toEqual(["b"]);
  fireEvent.change(screen.getByRole("searchbox"), { target: { value: "zz" } });
  expect(screen.getByText("Nothing matches “zz”.")).toBeTruthy();
});

test("missing data is named, and nothing is shown when all is well", () => {
  const page = { at: "", notes: [], sources: [{ name: "rest", at: null, stale: false }] };
  const { container, rerender } = render(<Notes page={page} error="" />);
  expect(container.textContent).toBe("");
  rerender(<Notes page={null} error="" />);
  expect(container.textContent).toBe("Loading…");
  rerender(<Notes page={{ ...page, sources: [{ name: "rest", at: null, stale: true }] }} error="" />);
  expect(container.textContent).toContain("REST servers: last answer never");
});

test("the heatmap gets brighter with the load", () => {
  expect(heatColor(0, 100)).toBe("rgb(22,22,22)");
  expect(heatColor(100, 100)).toBe("rgb(255,223,0)");
  expect(heatColor(5, 0)).toBe("rgb(22,22,22)");
});

test("a filter that fails does not show the result of the one before", async () => {
  const reply = (status: number, body: unknown) => Promise.resolve(new Response(JSON.stringify(body), { status }));
  vi.stubGlobal("fetch", (url: string) => (url.includes("server=b") ? reply(503, { error: "b does not answer" }) : reply(200, "all servers")));
  const Page = ({ path }: { path: string }) => {
    const { data, error } = useApi<string>(path, 0);
    return <p>{`${data} / ${error}`}</p>;
  };
  const { rerender } = render(<Page path="mysql?server=" />);
  expect(await screen.findByText("all servers /")).toBeTruthy();
  rerender(<Page path="mysql?server=b" />);
  expect(await screen.findByText("null / b does not answer")).toBeTruthy();
  vi.unstubAllGlobals();
});

test("the form of the limits", () => {
  const before = { ...NO_LIMITS, ratePerSec: 5, complexQueries: 3 };
  expect(readLimits({ memoryMb: " 100 ", ratePerSec: "" }, 1000, before)).toEqual({ ...NO_LIMITS, memoryMb: 100, complexQueries: 3 });
  expect(readLimits({ memoryMb: "1001" }, 1000)).toBe("Memory: the largest value is 1,000.");
  for (const bad of ["-1", "1.5", "1e3", "x"]) expect(readLimits({ memoryMb: bad }, 1000)).toContain("enter a whole number");
});

test("an administrator removes limits only after a question, a reader has no controls", async () => {
  // jsdom has no modal dialogs
  HTMLDialogElement.prototype.showModal = function () {
    this.open = true;
  };
  const sent: unknown[] = [];
  const row = { name: "shop", limits: { ...NO_LIMITS, memoryMb: 100 }, set: true, memory: 1, disk: 0, locked: false };
  const page = { at: "", notes: [], sources: [], databases: [row, { ...row, name: "locked", locked: true }], users: [], rateLimits: "off", mysqlUsersOff: true, maxLimit: 1000 };
  vi.stubGlobal("fetch", (_: string, init?: RequestInit) => {
    if (init?.method === "POST") sent.push(JSON.parse(String(init.body)));
    return Promise.resolve(new Response(JSON.stringify(page)));
  });
  const me = { user: "a", admin: true } as Me;
  const { unmount } = render(<QuotasPage me={me} />);
  fireEvent.click(await screen.findByLabelText("Change the limits of shop"));
  expect(screen.queryByLabelText("Change the limits of locked")).toBeNull();
  fireEvent.change(screen.getByLabelText(/^Memory \(MiB\)/), { target: { value: "" } });
  fireEvent.click(screen.getByText("Save"));
  expect(sent).toEqual([]);
  fireEvent.click(screen.getByText("Remove the limits"));
  await waitFor(() => expect(sent).toEqual([{ kind: "database", name: "shop", before: row.limits, after: null, remove: true }]));
  unmount();
  render(<QuotasPage me={{ ...me, admin: false }} />);
  await screen.findByText("shop");
  expect(screen.queryByText("Change")).toBeNull();
  expect(screen.queryByText("Add a database")).toBeNull();
  vi.unstubAllGlobals();
});

test("a window that was not counted in full is marked", () => {
  const now = Date.parse("2026-12-26T12:00:00Z");
  expect(counted(1500, "2026-12-26T11:00:00Z", 60, now)).toBe("1,500");
  expect(counted(1500, "2026-12-26T11:00:01Z", 60, now)).toBe("1,500*");
  expect(counted(0, null, 5, now)).toBe("0*");
});

test("the chart draws the copies that were most behind, in a fixed order", () => {
  const lines = delayLines({ a: [0, null], b: [9, 1], c: [3], d: [7], e: [5] });
  expect(lines.map((l) => l.key)).toEqual(["b", "c", "d", "e", "a"]);
});
