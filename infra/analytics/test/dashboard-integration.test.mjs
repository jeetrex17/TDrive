import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { DatabaseSync } from "node:sqlite";
import test from "node:test";

import dashboard from "../dashboard/worker.mjs";

test("renders real D1 aggregate views without exposing suppressed metrics or source snapshots", async () => {
  const db = new DatabaseSync(":memory:");
  try {
    db.exec(readFileSync(new URL("../migrations/0001_analytics.sql", import.meta.url), "utf8"));
    const day = new Date(Date.now() - 4 * 86_400_000).toISOString().slice(0, 10);
    db.prepare("INSERT INTO daily_totals VALUES (?, 'complete', 86, 45, 25, 0)").run(day);
    const metric = db.prepare("INSERT INTO daily_usage VALUES (?, ?, ?, ?, ?)");
    metric.run(day, "", "uploads", 124, 22);
    metric.run(day, "", "downloads", 91324567, 1);
    metric.run(day, "", "feature_gallery", 33, 33);
    metric.run(day, "US", "dau", 55, 55);
    db.prepare("INSERT INTO snapshots VALUES (?, ?, 1, NULL, 1, 0, 0, 0, 7, 0, 0, 0, 0, 0)")
      .run(day, "deadc0dedeadc0dedeadc0dedeadc0de");

    const env = {
      DASHBOARD_ACCESS_AUD: "test-audience",
      DB: {
        prepare(sql) {
          const prepared = db.prepare(sql);
          return {
            bind: (...values) => () => ({ success: true, results: prepared.all(...values) }),
          };
        },
        batch: async (statements) => statements.map((statement) => statement()),
      },
    };
    const request = new Request(`https://analytics.example.test/?days=30&day=${day}`);
    const response = await dashboard.fetch(request, env, { access: { aud: "test-audience" } });
    const html = await response.text();
    assert.equal(response.status, 200);
    assert.match(response.headers.get("cache-control"), /no-store/);
    assert.match(html, /Gallery/i);
    assert.match(html, /United States|\bUS\b/);
    assert.doesNotMatch(html, /deadc0de|91,324,567|91324567/);
  } finally {
    db.close();
  }
});
