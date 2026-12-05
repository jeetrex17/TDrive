import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { DatabaseSync } from "node:sqlite";
import { test } from "node:test";
import { createCollector, maintain } from "../collector.mjs";

const day = "2026-11-20";
const date = new Date(day + "T12:00:00Z");
const schema = readFileSync(new URL("../migrations/0001_analytics.sql", import.meta.url), "utf8");

function fixture(t, now = date, limit = async () => ({ success: true })) {
  const sqlite = new DatabaseSync(":memory:");
  t.after(() => sqlite.close());
  sqlite.exec(schema);
  const db = {
    prepare(sql) {
      return {
        bind(...values) {
          const statement = sqlite.prepare(sql);
          return {
            async first() { return statement.get(...values) ?? null; },
            async run() { return { success: true, meta: statement.run(...values) }; },
            syncRun() { return statement.run(...values); },
          };
        },
      };
    },
    async batch(statements) {
      sqlite.exec("BEGIN");
      try {
        const results = statements.map((statement) => ({ success: true, meta: statement.syncRun() }));
        sqlite.exec("COMMIT");
        return results;
      } catch (error) {
        sqlite.exec("ROLLBACK");
        throw error;
      }
    },
  };
  const env = { DB: db, COLLECT: "on", LIMITER_SECRET: "synthetic fixture key for tests only", LIMITER: { limit } };
  const worker = createCollector(() => now);
  async function send(overrides = {}, country = "IN", extras = {}) {
    const report = {
      version: 1, day, token: "a".repeat(32), sequence: 1, active: true,
      setup: false, activated: false, returned: false, uploads: 0,
      uploaded_mib: 0, downloads: 0, downloaded_mib: 0, streamed_minutes: 0, features: 0,
      ...overrides,
    };
    const request = new Request("https://example.test/v1/snapshot", {
      method: "POST", headers: {
        "Content-Type": "application/json", "CF-Connecting-IP": "203.0.113.7",
      }, body: JSON.stringify(report), ...extras,
    });
    Object.defineProperty(request, "cf", { value: { country } });
    return worker.fetch(request, env);
  }
  return { sqlite, db, env, send };
}

test("persists cumulative snapshots once and fixes country on first active report", async (t) => {
  const { sqlite, send } = fixture(t);
  assert.equal((await send({ active: false }, "BR")).status, 204);
  assert.equal((await send({ sequence: 2, uploads: 3, uploaded_mib: 100 }, "IN")).status, 204);
  assert.equal((await send({ sequence: 3, uploads: 4, uploaded_mib: 150 }, "CA")).status, 204);
  assert.equal((await send({ sequence: 2, uploads: 3, uploaded_mib: 100 }, "IN")).status, 204);
  const rows = sqlite.prepare("SELECT uploads, uploaded_mib, country FROM snapshots").all();
  assert.deepEqual(rows.map((row) => ({ ...row })), [{ uploads: 4, uploaded_mib: 150, country: "IN" }]);
});

test("forbids unexpected data, invalid combinations and oversized bodies", async (t) => {
  const { sqlite, send } = fixture(t);
  for (const report of [
    { country: "IN" }, { filename: "photo.jpg" }, { version: 2 }, { features: 128 },
    { active: false, returned: true }, { setup: false, activated: true }, { token: "abc" },
  ]) {
    assert.equal((await send(report)).status, 400);
  }
  assert.equal((await send({}, "IN", { body: " ".repeat(4000) })).status, 413);
  assert.equal(sqlite.prepare("SELECT COUNT(*) AS total FROM snapshots").get().total, 0);
});

test("disables ingestion and applies rate limits without persisting IPs", async (t) => {
  const { sqlite, env, send } = fixture(t, date, async () => ({ success: false }));
  assert.equal((await send()).status, 429);
  env.COLLECT = "off";
  assert.equal((await send()).status, 503);
  assert.equal(sqlite.prepare("SELECT COUNT(*) AS total FROM snapshots").get().total, 0);
});

test("accepts delayed snapshots without assigning their apparent country", async (t) => {
  const { sqlite, send } = fixture(t, new Date("2026-11-22T23:59:59Z"));
  assert.equal((await send()).status, 204);
  assert.equal((await send({ day: "2026-11-19" })).status, 410);
  assert.equal((await send({ day: "2026-11-23" })).status, 400);
  assert.equal(sqlite.prepare("SELECT country FROM snapshots").get().country, null);
});

test("rolls up aggregate cohort rates without connecting installation tokens across days", async (t) => {
  const { db, sqlite } = fixture(t);
  const insert = sqlite.prepare("INSERT INTO snapshots VALUES (?, ?, 1, 'IN', 1, ?, ?, ?, 0, 0, 0, 0, 0, 0)");
  for (let i = 0; i < 40; i++) insert.run("2026-11-20", String(i), 1, i < 24 ? 1 : 0, 0);
  for (let i = 0; i < 12; i++) insert.run("2026-11-27", "different" + i, 0, 0, 1);
  await maintain(db, new Date("2026-11-23T00:30:00Z"));
  await maintain(db, new Date("2026-11-30T00:30:00Z"));
  await maintain(db, new Date("2026-11-30T01:30:00Z"));
  const stats = sqlite.prepare("SELECT setup_count, activated_count, activation_rate, day7_returns, day7_retention_rate FROM dashboard_daily WHERE day = ?").get(day);
  assert.deepEqual({ ...stats }, {
    setup_count: 40, activated_count: 24, activation_rate: 0.6,
    day7_returns: 12, day7_retention_rate: 0.5,
  });
  assert.equal(sqlite.prepare("SELECT COUNT(*) AS total FROM snapshots").get().total, 0);
});

test("withholds geographic breakdown when its only sparse bucket would be exposed by subtraction", async (t) => {
  const { db, sqlite } = fixture(t);
  const insert = sqlite.prepare("INSERT INTO snapshots VALUES (?, ?, 1, ?, 1, 0, 0, 0, 1, 50, 0, 0, 0, 1)");
  for (let i = 0; i < 20; i++) insert.run(day, "in" + i, "IN");
  for (let i = 0; i < 4; i++) insert.run(day, "br" + i, "BR");
  await maintain(db, new Date("2026-11-23T00:00:00Z"));
  assert.equal(sqlite.prepare("SELECT COUNT(*) AS total FROM dashboard_country").get().total, 0);
  assert.equal(sqlite.prepare("SELECT dau FROM dashboard_daily WHERE day = ?").get(day).dau, 24);
});

test("merges multiple sparse countries into Other when eligible and leaves distinct unknown data", async (t) => {
  const { db, sqlite } = fixture(t);
  const insert = sqlite.prepare("INSERT INTO snapshots VALUES (?, ?, 1, ?, 1, 0, 0, 0, 1, 50, 0, 0, 0, 1)");
  for (const [country, size] of [["IN", 20], ["BR", 5], ["CA", 6], [null, 11]]) {
    for (let i = 0; i < size; i++) insert.run(day, country + String(i), country);
  }
  await maintain(db, new Date("2026-11-23T00:00:00Z"));
  const rows = sqlite.prepare("SELECT country, value FROM dashboard_country WHERE metric = 'dau' ORDER BY country").all();
  assert.deepEqual(rows.map((row) => ({ ...row })), [
    { country: "IN", value: 20 }, { country: "Other", value: 11 }, { country: "Unknown", value: 11 },
  ]);
});

test("purges expired detail independently of rollup and marks missing days incomplete", async (t) => {
  const { db, sqlite } = fixture(t);
  sqlite.prepare("INSERT INTO snapshots VALUES (?, ?, 1, 'IN', 1, 0, 0, 0, 0, 0, 0, 0, 0, 0)").run(day, "a");
  await maintain(db, new Date("2026-11-24T00:00:00Z"));
  assert.equal(sqlite.prepare("SELECT COUNT(*) AS total FROM snapshots").get().total, 0);
  const result = sqlite.prepare("SELECT status, dau FROM dashboard_daily WHERE day = ?").get(day);
  assert.deepEqual({ ...result }, { status: "incomplete", dau: null });
});

test("withholds funnel rates when either outcome is a small nonzero group", (t) => {
  const { sqlite } = fixture(t);
  const add = sqlite.prepare("INSERT INTO daily_totals VALUES (?, 'complete', 30, ?, ?, ?)");
  add.run("2026-11-01", 30, 28, 0);
  add.run("2026-11-08", 30, 20, 12);
  add.run("2026-11-15", 30, 20, 18);
  add.run("2026-11-22", 30, 0, 1);
  const stats = sqlite.prepare(`
    SELECT activated_count, activation_rate, day7_returns, day7_retention_rate, day7_cohort_size
    FROM dashboard_daily WHERE day = ?
  `);
  const hidden = { day7_returns: null, day7_retention_rate: null, day7_cohort_size: null };
  assert.deepEqual({ ...stats.get("2026-11-01") }, {
    activated_count: null, activation_rate: null, ...hidden,
  });
  for (const date of ["2026-11-08", "2026-11-15"]) {
    assert.deepEqual({ ...stats.get(date) }, {
      activated_count: 20, activation_rate: 20 / 30, ...hidden,
    });
  }
});

test("withholds weekly totals when daily subtraction would expose a sparse day", (t) => {
  const { sqlite } = fixture(t);
  const total = sqlite.prepare("INSERT INTO daily_totals VALUES (?, 'complete', 30, 0, 0, 0)");
  const usage = sqlite.prepare("INSERT INTO daily_usage VALUES (?, '', ?, ?, ?)");
  for (let dayOfMonth = 23; dayOfMonth <= 29; dayOfMonth++) {
    const currentDay = "2026-11-" + dayOfMonth;
    total.run(currentDay);
    usage.run(currentDay, "uploads", 40, 20);
    usage.run(currentDay, "uploaded_mib", 300, dayOfMonth === 23 ? 1 : 20);
  }
  const week = sqlite.prepare("SELECT week, uploads, uploaded_mib FROM dashboard_weekly").get();
  assert.deepEqual({ ...week }, { week: "2026-11-23", uploads: 280, uploaded_mib: null });
});

test("does not display partial metrics or retention from a reporting outage", (t) => {
  const { sqlite } = fixture(t);
  sqlite.exec(`
    INSERT INTO daily_totals VALUES
      ('2026-11-20', 'complete', 30, 30, 20, 0),
      ('2026-11-27', 'incomplete', 30, 30, 20, 10);
    INSERT INTO daily_usage VALUES ('2026-11-27', '', 'uploads', 123, 22);
  `);
  const affected = sqlite.prepare("SELECT dau, setup_count, activation_rate FROM dashboard_daily WHERE day = ?").get("2026-11-27");
  assert.deepEqual({ ...affected }, { dau: null, setup_count: null, activation_rate: null });
  const cohort = sqlite.prepare("SELECT day7_returns, day7_retention_rate, day7_complete FROM dashboard_daily WHERE day = ?").get(day);
  assert.deepEqual({ ...cohort }, { day7_returns: null, day7_retention_rate: null, day7_complete: 0 });
  assert.equal(sqlite.prepare("SELECT COUNT(*) AS total FROM dashboard_usage").get().total, 0);
});
