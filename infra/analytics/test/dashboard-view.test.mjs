import assert from "node:assert/strict";
import test from "node:test";

import { renderDashboard } from "../dashboard/view.mjs";

const empty = {
  daily: [], usage: [], weekly: [], features: [], countries: [],
  days: 30, selectedDay: "", countryMetric: "dau", nonce: "test-nonce",
};

test("shows an actionable empty state and no chart data when no reports exist", () => {
  const html = renderDashboard(empty);

  assert.match(html, /No finalized reports yet/);
  assert.match(html, /href="\/\?days=30&amp;countryMetric=dau" aria-current="page"/);
  assert.match(html, /style nonce="test-nonce"/);
  assert.doesNotMatch(html, /<script/);
});

test("shows all chart groups and converts units without overriding suppressed and zero metrics", () => {
  const html = renderDashboard({
    ...empty,
    daily: [{ day: "2026-11-16", status: "complete", dau: 38, activation_rate: 0, day7_retention_rate: null }],
    usage: [
      { day: "2026-11-16", metric: "uploads", value: 200 },
      { day: "2026-11-16", metric: "uploaded_mib", value: 2048 },
      { day: "2026-11-16", metric: "downloads", value: 42 },
      { day: "2026-11-16", metric: "downloaded_mib", value: 1024 },
      { day: "2026-11-16", metric: "streamed_minutes", value: 750 },
    ],
    weekly: [{ week: "2026-11-16", average_dau: 42, uploads: 300, uploaded_mib: 2048, downloads: 90, downloaded_mib: 1024, streamed_minutes: 750 }],
    features: [{ day: "2026-11-16", metric: "feature_gallery", installations: 19, share: 0.5 }],
    countries: [{ day: "2026-11-16", metric: "dau", country: "IN", value: 21, share: 0.5526315789 }],
    selectedDay: "2026-11-16",
  });

  for (const text of ["Daily active installations", "First-day activation", "Day 7 retention", "Files transferred", "Data transferred", "Streaming hours", "Most-used features", "Countries", "Weekly trends", "Gallery", "India", "55.3%", "12.5 h", "2 GiB", "0%"]) {
    assert.ok(html.includes(text), text);
  }
  assert.match(html, /No reportable values in this range/);
  assert.match(html, /value="2026-11-16" selected/);
});

test("escapes values even when an unexpected label or nonce reaches the view", () => {
  const html = renderDashboard({
    ...empty,
    daily: [{ day: "2026-11-16", status: "complete", dau: 15 }],
    selectedDay: "2026-11-16",
    countries: [{ day: "2026-11-16", metric: "dau", country: "A<&", value: 15, share: 1 }],
    nonce: 'a"b',
  });

  assert.ok(html.includes("A&lt;&amp;"));
  assert.ok(html.includes('nonce="a&quot;b"'));
  assert.ok(!html.includes("A<&"));
});
