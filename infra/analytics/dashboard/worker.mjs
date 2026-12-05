import { renderDashboard } from "./view.mjs";

const dateWindows = [7, 30, 90];
const countryMetrics = [
  "dau", "uploads", "uploaded_mib", "downloads", "downloaded_mib", "streamed_minutes",
  "feature_upload", "feature_download", "feature_gallery", "feature_streaming",
  "feature_photo_backup", "feature_shared_drive", "feature_mount",
];

const sql = {
  daily: `
    SELECT day, status, dau, setup_count, activated_count, activation_rate,
      day7_returns, day7_retention_rate, day7_cohort_size, day7_complete
    FROM dashboard_daily WHERE day BETWEEN ?1 AND ?2 ORDER BY day
  `,
  usage: `
    SELECT day, metric, value, contributors
    FROM dashboard_usage WHERE day BETWEEN ?1 AND ?2 ORDER BY day, metric
  `,
  weekly: `
    SELECT week, average_dau, uploads, uploaded_mib, downloads, downloaded_mib, streamed_minutes
    FROM dashboard_weekly WHERE week BETWEEN ?1 AND ?2 ORDER BY week
  `,
  features: `
    SELECT day, metric, installations, share
    FROM dashboard_features WHERE day = ?1 ORDER BY installations DESC, metric
  `,
  country: `
    SELECT day, country, metric, value, contributors, share
    FROM dashboard_country WHERE day = ?1 AND metric = ?2 ORDER BY value DESC, country LIMIT 250
  `,
};

function utcDate(date, daysAgo = 0) {
  const adjusted = new Date(date);
  adjusted.setUTCDate(adjusted.getUTCDate() - daysAgo);
  return adjusted.toISOString().slice(0, 10);
}

function startOfWeek(day) {
  const date = new Date(day);
  return utcDate(date, (date.getUTCDay() + 6) % 7);
}

function readResults(results) {
  return results.map(({ success, results: rows }) => {
    if (!success || !Array.isArray(rows)) throw new Error("Dashboard read did not complete");
    return rows;
  });
}

async function readDashboard(db, params, date) {
  const requestedDays = Number(params.get("days"));
  const days = dateWindows.includes(requestedDays) ? requestedDays : 30;
  const requestedMetric = params.get("countryMetric");
  const countryMetric = countryMetrics.includes(requestedMetric) ? requestedMetric : "dau";
  const requestedDay = params.get("day");
  const start = utcDate(date, days - 1);
  const end = utcDate(date);
  const [daily, usage, weekly] = readResults(await db.batch([
    db.prepare(sql.daily).bind(start, end),
    db.prepare(sql.usage).bind(start, end),
    db.prepare(sql.weekly).bind(startOfWeek(start), end),
  ]));
  const selectedDay = daily.find((row) => row.status === "complete" && row.day === requestedDay)?.day ??
    daily.findLast((row) => row.status === "complete")?.day ?? "";
  const [features, countries] = selectedDay ? readResults(await db.batch([
    db.prepare(sql.features).bind(selectedDay),
    db.prepare(sql.country).bind(selectedDay, countryMetric),
  ])) : [[], []];
  return { daily, usage, weekly, features, countries, days, selectedDay, countryMetric };
}

function styleNonce() {
  return btoa(String.fromCharCode(...crypto.getRandomValues(new Uint8Array(18))));
}

function response(body, status, headers = {}) {
  return new Response(body, {
    status,
    headers: {
      "Cache-Control": "private, no-store",
      "Content-Security-Policy": "default-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'",
      "Content-Type": "text/plain; charset=utf-8",
      "Cross-Origin-Resource-Policy": "same-origin",
      "Referrer-Policy": "no-referrer",
      "X-Content-Type-Options": "nosniff",
      "X-Robots-Tag": "noindex, nofollow",
      ...headers,
    },
  });
}

export function createDashboard({ now = () => new Date(), render = renderDashboard } = {}) {
  return {
    async fetch(request, env, ctx) {
      const audience = env?.DASHBOARD_ACCESS_AUD;
      // Only the edge-provided Access context is trusted. A header alone is never proof of sign-in.
      if (typeof audience !== "string" || !audience || ctx?.access?.aud !== audience) {
        return response("Cloudflare Access is required.", 403);
      }

      const url = new URL(request.url);
      if (url.pathname !== "/") return response("Not found.", 404);
      if (request.method !== "GET") return response("Method not allowed.", 405, { Allow: "GET" });

      try {
        const data = await readDashboard(env.DB, url.searchParams, now());
        const nonce = styleNonce();
        return response(render({ ...data, nonce }), 200, {
          "Content-Type": "text/html; charset=utf-8",
          "Content-Security-Policy": `default-src 'none'; style-src 'nonce-${nonce}'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'`,
        });
      } catch {
        return response("Analytics is temporarily unavailable.", 503);
      }
    },
  };
}

export default createDashboard();
