import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { DatabaseSync } from "node:sqlite";
import { test } from "node:test";
import { createDashboard } from "../dashboard/worker.mjs";

const audience = "private-dashboard-audience";
const approved = { access: { aud: audience } };
const schema = readFileSync(new URL("../migrations/0001_analytics.sql", import.meta.url), "utf8");

function fixture(t) {
  const sqlite = new DatabaseSync(":memory:");
  t.after(() => sqlite.close());
  sqlite.exec(schema);
  sqlite.exec(`
    INSERT INTO daily_totals VALUES
      ('2026-11-23', 'complete', 120, 40, 24, 0),
      ('2026-11-24', 'complete', 124, 40, 24, 12),
      ('2026-11-25', 'complete', 125, 40, 24, 12),
      ('2026-11-26', 'complete', 126, 40, 24, 12),
      ('2026-11-27', 'complete', 127, 40, 24, 12),
      ('2026-11-28', 'complete', 128, 40, 24, 12),
      ('2026-11-29', 'complete', 129, 40, 24, 12),
      ('2026-11-30', 'complete', 140, 40, 24, 12),
      ('2026-12-01', 'complete', 150, 40, 24, 12),
      ('2026-12-02', 'incomplete', NULL, NULL, NULL, NULL);
    INSERT INTO daily_usage VALUES
      ('2026-11-30', '', 'uploads', 136, 16),
      ('2026-11-30', 'US', 'uploads', 50, 10),
      ('2026-11-30', 'CA', 'uploads', 40, 8),
      ('2026-12-01', '', 'uploads', 145, 20),
      ('2026-12-01', '', 'feature_gallery', 78, 78),
      ('2026-12-01', '', 'feature_streaming', 85, 85),
      ('2026-12-01', '', 'feature_mount', 1, 1),
      ('2026-12-01', 'IN', 'dau', 99, 99),
      ('2026-12-01', 'Other', 'dau', 51, 51);
    INSERT INTO snapshots VALUES
      ('2026-12-03', 'private-installation-token', 1, 'IN', 1, 0, 0, 0, 1, 1, 0, 0, 0, 1);
  `);
  const statements = [];
  const db = {
    prepare(sql) {
      assert.match(sql.trim(), /^SELECT\b/i);
      assert.doesNotMatch(sql, /\b(?:snapshots|daily_totals|daily_usage)\b/);
      assert.match(sql, /\bFROM dashboard_(?:daily|usage|weekly|features|country)\b/);
      statements.push(sql);
      const statement = sqlite.prepare(sql);
      return {
        bind(...parameters) {
          // D1 accepts anonymous positional bindings. Normalize SQLite's named binding API for ?N.
          const values = Object.fromEntries(parameters.map((value, index) => [String(index + 1), value]));
          return { read: () => ({ success: true, results: statement.all(values) }) };
        },
      };
    },
    async batch(queries) { return queries.map((query) => query.read()); },
  };
  const rendered = [];
  const worker = createDashboard({
    now: () => new Date("2026-12-05T14:00:00Z"),
    render: (data) => {
      rendered.push(data);
      return "<!doctype html><title>Analytics</title>";
    },
  });
  return { worker, statements, rendered, env: { DB: db, DASHBOARD_ACCESS_AUD: audience } };
}

test("does not query D1 for missing, forged, or wrong Access context", async (t) => {
  const { worker, statements, env } = fixture(t);
  const forged = new Request("https://dashboard.example.test/", {
    headers: { "Cf-Access-Jwt-Assertion": audience },
  });
  const wrong = { access: { aud: "other-audience" } };
  const noPolicy = { ...env, DASHBOARD_ACCESS_AUD: "" };
  for (const [config, ctx] of [[env, {}], [env, wrong], [noPolicy, approved]]) {
    const response = await worker.fetch(forged, config, ctx);
    assert.equal(response.status, 403);
    assert.match(response.headers.get("cache-control"), /no-store/);
  }
  assert.deepEqual(statements, []);
});

test("renders only aggregate views and protects signed-in responses from caching", async (t) => {
  const { worker, rendered, statements, env } = fixture(t);
  const request = new Request("https://dashboard.example.test/?days=30");
  const response = await worker.fetch(request, env, approved);
  assert.equal(response.status, 200, await response.text());
  assert.match(response.headers.get("cache-control"), /private, no-store/);
  assert.equal(response.headers.get("referrer-policy"), "no-referrer");
  const [data] = rendered;
  assert.ok(response.headers.get("content-security-policy").includes(`style-src 'nonce-${data.nonce}'`));
  assert.equal(statements.length, 5);
  assert.equal(data.days, 30);
  assert.equal(data.selectedDay, "2026-12-01");
  assert.equal(data.daily.at(-1).status, "incomplete");
  assert.equal(data.daily.find((row) => row.day === "2026-11-23").day7_retention_rate, 0.5);
  assert.deepEqual(data.features.map((row) => row.metric), ["feature_streaming", "feature_gallery"]);
  assert.deepEqual(data.countries.map((row) => row.country), ["IN", "Other"]);
  assert.deepEqual(data.weekly.map((row) => row.week), ["2026-11-23"]);
  assert.doesNotMatch(JSON.stringify(data), /private-installation-token/);
});

test("applies bounded time ranges and only accepts published days and allowed metrics", async (t) => {
  const { worker, rendered, env } = fixture(t);
  for (const search of [
    "?days=7&day=2026-11-30&countryMetric=uploads",
    "?days=7&day=2026-11-23&countryMetric=invalid",
    "?days=9999&day=2026-12-02&countryMetric=dau",
  ]) {
    const response = await worker.fetch(new Request(`https://dashboard.example.test/${search}`), env, approved);
    assert.equal(response.status, 200, await response.text());
  }
  assert.equal(rendered[0].daily[0].day, "2026-11-29");
  assert.equal(rendered[0].selectedDay, "2026-11-30");
  assert.equal(rendered[0].countryMetric, "uploads");
  assert.deepEqual(rendered[0].countries.map((row) => row.country), ["US"]);
  assert.equal(rendered[1].selectedDay, "2026-12-01");
  assert.equal(rendered[1].countryMetric, "dau");
  assert.equal(rendered[2].days, 30);
  assert.equal(rendered[2].selectedDay, "2026-12-01");
});

test("rejects other paths and methods before reading D1, and hides D1 errors", async (t) => {
  const { worker, statements, env } = fixture(t);
  for (const [path, method, status] of [["/data", "GET", 404], ["/", "POST", 405]]) {
    const response = await worker.fetch(new Request(`https://dashboard.example.test${path}`, { method }), env, approved);
    assert.equal(response.status, status);
  }
  assert.deepEqual(statements, []);
  const broken = { ...env, DB: { prepare() { throw new Error("internal diagnostic"); } } };
  const response = await worker.fetch(new Request("https://dashboard.example.test/"), broken, approved);
  assert.equal(response.status, 503);
  assert.doesNotMatch(await response.text(), /internal diagnostic/);
});
