import { aggregateUsage, completeDay, upsertSnapshot } from "./queries.mjs";

const oneDay = 86_400_000;
const maxBodyBytes = 2048;
const maxCounter = 2_147_483_647;
const encoder = new TextEncoder();
const booleanFields = ["active", "setup", "activated", "returned"];
const counterFields = ["uploads", "uploaded_mib", "downloads", "downloaded_mib"];
const fieldNames = new Set([
  "version", "day", "token", "sequence", ...booleanFields, ...counterFields,
  "streamed_minutes", "features",
]);

function response(status) {
  return new Response(null, { status, headers: { "Cache-Control": "no-store" } });
}

function boundedInteger(value, upper, lower = 0) {
  return Number.isInteger(value) && value >= lower && value <= upper;
}

function dayString(time) {
  return new Date(time).toISOString().slice(0, 10);
}

function parseDay(value) {
  if (typeof value !== "string" || !/^\d{4}-\d{2}-\d{2}$/.test(value)) return NaN;
  const time = Date.parse(value + "T00:00:00Z");
  return Number.isFinite(time) && dayString(time) === value ? time : NaN;
}

function validReport(report) {
  return report !== null && typeof report === "object" && !Array.isArray(report)
    && Object.keys(report).length === fieldNames.size
    && Object.keys(report).every((field) => fieldNames.has(field))
    && report.version === 1
    && typeof report.token === "string" && /^[a-f0-9]{32}$/.test(report.token)
    && boundedInteger(report.sequence, maxCounter, 1)
    && booleanFields.every((field) => typeof report[field] === "boolean")
    && counterFields.every((field) => boundedInteger(report[field], maxCounter))
    && boundedInteger(report.streamed_minutes, 1440)
    && boundedInteger(report.features, 127)
    && (!report.setup || report.active)
    && (!report.activated || report.setup)
    && (!report.returned || (report.active && !report.setup));
}

async function parseBody(request) {
  if (Number(request.headers.get("Content-Length")) > maxBodyBytes) return { status: 413 };
  const reader = request.body?.getReader();
  if (!reader) return { status: 400 };
  const decoder = new TextDecoder("utf-8", { fatal: true });
  let text = "";
  let bytes = 0;
  try {
    while (true) {
      const { done, value } = await reader.read();
      if (done) break;
      bytes += value.byteLength;
      if (bytes > maxBodyBytes) {
        await reader.cancel();
        return { status: 413 };
      }
      text += decoder.decode(value, { stream: true });
    }
    return { report: JSON.parse(text + decoder.decode()) };
  } catch {
    return { status: 400 };
  } finally {
    reader.releaseLock();
  }
}

function countryFor(request) {
  const country = request.cf?.country;
  return typeof country === "string" && /^[A-Z]{2}$/.test(country)
    && country !== "XX" && country !== "T1" ? country : null;
}

async function throttleKey(request, secret, now) {
  if (typeof secret !== "string" || secret.length < 32) throw new Error("Missing limiter secret");
  const key = await crypto.subtle.importKey(
    "raw", encoder.encode(secret), { name: "HMAC", hash: "SHA-256" }, false, ["sign"],
  );
  const address = request.headers.get("CF-Connecting-IP") ?? "unknown";
  const signature = await crypto.subtle.sign(
    "HMAC", key, encoder.encode(dayString(now) + "\0" + address),
  );
  return new Uint8Array(signature, 0, 16).toHex();
}

async function store(db, report, country) {
  const {
    day, token, sequence, active, setup, activated, returned,
    uploads, uploaded_mib, downloads, downloaded_mib, streamed_minutes, features,
  } = report;
  const accepted = await db.prepare(upsertSnapshot).bind(
    day, token, sequence, country, Number(active), Number(setup), Number(activated),
    Number(returned), uploads, uploaded_mib, downloads, downloaded_mib, streamed_minutes, features,
  ).first();
  if (accepted !== null) return 204;
  const current = await db.prepare(`
    SELECT sequence, active, setup, activated, returned, uploads, uploaded_mib, downloads,
      downloaded_mib, streamed_minutes, features
    FROM snapshots WHERE day = ?1 AND token = ?2
  `).bind(day, token).first();
  if (!current) return 410;
  return current.sequence >= sequence
    && booleanFields.every((field) => current[field] >= Number(report[field]))
    && counterFields.every((field) => current[field] >= report[field])
    && current.streamed_minutes >= streamed_minutes
    && (current.features & features) === features ? 204 : 409;
}

export function createCollector(clock = () => new Date()) {
  return {
    async fetch(request, env) {
      if (new URL(request.url).pathname !== "/v1/snapshot") return response(404);
      if (request.method !== "POST") return response(405);
      if (env.COLLECT !== "on") return response(503);
      if (request.headers.get("Content-Type")?.split(";")[0].trim().toLowerCase()
          !== "application/json") return response(415);
      const now = +clock();
      try {
        // Only the rotating digest reaches the limiter. It never enters D1.
        const key = await throttleKey(request, env.LIMITER_SECRET, now);
        if (!(await env.LIMITER.limit({ key })).success) return response(429);
        const parsed = await parseBody(request);
        if (parsed.status) return response(parsed.status);
        const report = parsed.report;
        if (!validReport(report)) return response(400);
        const start = parseDay(report.day);
        if (!Number.isFinite(start) || start > now) return response(400);
        if (now >= start + oneDay * 3) return response(410);
        const country = report.active && report.day === dayString(now) ? countryFor(request) : null;
        return response(await store(env.DB, report, country));
      } catch {
        return response(503);
      }
    },

    async scheduled(_controller, env) {
      await maintain(env.DB, clock());
    },
  };
}

export async function maintain(db, now) {
  const today = parseDay(dayString(now));
  const expired = dayString(today - 4 * oneDay);
  const settled = dayString(today - 3 * oneDay);
  const oneYearAgo = dayString(today - 365 * oneDay);
  // Expiry and finalization are separate transactions so a failing rollup cannot
  // prevent expiry. Invocations compete safely through the same D1 primary.
  await db.batch([
    db.prepare(`
      INSERT OR IGNORE INTO daily_totals (day, status)
      SELECT DISTINCT day, 'incomplete' FROM snapshots WHERE day <= ?1
    `).bind(expired),
    db.prepare("DELETE FROM snapshots WHERE day <= ?1").bind(expired),
    db.prepare("DELETE FROM daily_totals WHERE day < ?1").bind(oneYearAgo),
    db.prepare("DELETE FROM daily_usage WHERE day < ?1").bind(oneYearAgo),
  ]);
  await db.batch([
    db.prepare(completeDay).bind(settled),
    db.prepare(aggregateUsage).bind(settled),
    db.prepare("DELETE FROM snapshots WHERE day = ?1").bind(settled),
  ]);
}

export default createCollector();
