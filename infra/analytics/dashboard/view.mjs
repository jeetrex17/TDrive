import { styles } from "./styles.mjs";

const count = new Intl.NumberFormat("en", { maximumFractionDigits: 1 });
const percentage = new Intl.NumberFormat("en", { style: "percent", maximumFractionDigits: 1 });
const date = new Intl.DateTimeFormat("en", { month: "short", day: "numeric", timeZone: "UTC" });
const countryNames = new Intl.DisplayNames(["en"], { type: "region" });
const step = 86_400_000;

const metricNames = {
  dau: "Active installations",
  uploads: "Files uploaded",
  downloads: "Files downloaded",
  uploaded_mib: "Data uploaded",
  downloaded_mib: "Data downloaded",
  streamed_minutes: "Streaming hours",
  feature_upload: "Uploads",
  feature_download: "Downloads",
  feature_gallery: "Gallery",
  feature_streaming: "Streaming",
  feature_photo_backup: "Photo backup",
  feature_shared_drive: "Shared drives",
  feature_mount: "Mounts",
};

function escape(value) {
  return String(value ?? "").replace(/[&<>"']/g, (char) => ({
    "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;",
  })[char]);
}

function number(value) {
  return Number.isFinite(value) ? count.format(value) : "—";
}

function percent(value) {
  return Number.isFinite(value) ? percentage.format(value) : "—";
}

function volume(value) {
  if (!Number.isFinite(value)) return "—";
  if (value < 1024) return `${number(value)} MiB`;
  if (value < 1024 ** 2) return `${number(value / 1024)} GiB`;
  return `${number(value / 1024 ** 2)} TiB`;
}

function hours(value) {
  if (!Number.isFinite(value)) return "—";
  if (value > 0 && value < 3) return "<0.05 h";
  return `${number(value / 60)} h`;
}

function formatMetric(metric, value) {
  if (metric.endsWith("_mib")) return volume(value);
  if (metric === "streamed_minutes") return hours(value);
  return number(value);
}

function formatDate(value) {
  const time = Date.parse(value);
  return Number.isFinite(time) ? date.format(time) : value;
}

function level(value, max) {
  return Number.isFinite(value) ? Math.min(100, Math.max(0, Math.round(value * 100 / max))) : 0;
}

function scales(points, ranges, explicit) {
  if (explicit) return explicit;
  const largest = Math.max(1, ...points.flatMap((point) => ranges.map((range) => point[range.key] ?? 0)));
  const step = 10 ** Math.floor(Math.log10(largest));
  return Math.ceil(largest / step) * step;
}

function dateSeries(rows, key, interval = 1) {
  if (!rows.length) return [];
  const byDay = new Map(rows.map((row) => [row[key], row]));
  const first = Date.parse(rows[0][key]);
  const last = Date.parse(rows.at(-1)[key]);
  const result = [];
  for (let at = first; at <= last; at += interval * step) {
    const value = new Date(at).toISOString().slice(0, 10);
    result.push(byDay.get(value) ?? { [key]: value });
  }
  return result;
}

function heading(title, label, size = "h3") {
  return `<div class="panel-heading"><${size}>${escape(title)}</${size}>${label ? `<p class="note">${escape(label)}</p>` : ""}</div>`;
}

const series = (key, label, format = number) => ({ key, label, format });

function chart(title, points, ranges, options = {}) {
  const { key = "day", label = "", prominent = false, max, details = [] } = options;
  const hasData = points.some((point) => ranges.some((range) => Number.isFinite(point[range.key])));
  const display = hasData
    ? chartBody(points, ranges, key, scales(points, ranges, max))
    : '<p class="chart-empty">No reportable values in this range.</p>';
  const hasDetails = points.some((point) => details.some((range) => Number.isFinite(point[range.key])));
  const table = hasData || hasDetails ? chartTable(title, points, [...ranges, ...details], key) : "";

  return `<figure class="panel${prominent ? " primary-chart" : ""}">${heading(title, label, prominent ? "h2" : "h3")}${display}${table}</figure>`;
}

function chartBody(points, ranges, key, max) {
  const labels = ranges.length > 1
    ? `<ul class="legend">${ranges.map((range, index) => `<li><i class="swatch${index ? " secondary" : ""}" aria-hidden="true"></i>${escape(range.label)}</li>`).join("")}</ul>`
    : "";
  const columns = points.map((point) => {
    const bars = ranges.map(({ key: field, label, format }, index) => {
      const value = point[field];
      const bar = `bar level-${level(value, max)}${index ? " secondary" : ""}${Number.isFinite(value) ? "" : " missing"}`;
      return `<span class="${bar}" title="${escape(`${point[key]} • ${label} ${format(value)}`)}"></span>`;
    });
    return `<div class="column">${bars.join("")}</div>`;
  }).join("");
  const scale = [max, max / 2, 0].map((value) => `<span>${escape(ranges[0].format(value))}</span>`).join("");
  const first = points[0][key], last = points.at(-1)[key];
  const axis = first === last ? [first] : [first, last];
  return `${labels}<div class="chart-layout" aria-hidden="true">
    <div class="scale">${scale}</div><div class="columns">${columns}</div>
    <div class="axis">${axis.map((day) => `<span>${escape(formatDate(day))}</span>`).join("")}</div>
  </div>`;
}

function chartTable(title, points, ranges, key) {
  const header = ranges.map(({ label }) => `<th scope="col">${escape(label)}</th>`).join("");
  const rows = points.map((point) => {
    const cells = ranges.map(({ key: field, format }) => `<td>${escape(format(point[field]))}</td>`).join("");
    return `<tr><th scope="row">${escape(point[key])}</th>${cells}</tr>`;
  }).join("");
  return `<details class="data"><summary>View data</summary><div class="table-wrap" tabindex="0" aria-label="${escape(title)} data">
    <table aria-label="${escape(title)}"><thead><tr><th scope="col">${key === "week" ? "Week of" : "UTC date"}</th>${header}</tr></thead><tbody>${rows}</tbody></table>
  </div></details>`;
}

function rankRow({ name, value, share }, metric, max) {
  const formatted = formatMetric(metric, value);
  // The bar uses the reported share where available so withheld countries do not appear in its denominator.
  const bar = Number.isFinite(share) ? level(share, 1) : level(value, max);
  return `<li><span class="rank-name">${escape(name)}</span>
    <span class="rank-value">${escape(formatted)}${Number.isFinite(share) ? ` · ${escape(percent(share))}` : ""}</span>
    <span class="rank-track" aria-hidden="true"><span class="rank-fill level-${bar}"></span></span>
  </li>`;
}

function rank(title, label, rows, metric) {
  const max = Math.max(1, ...rows.map(({ value }) => value));
  const content = rows.length ? `<ol class="rank-list" role="list">${rows.map((row) => rankRow(row, metric, max)).join("")}</ol>` :
    '<p class="chart-empty">No reportable breakdown for this selection.</p>';
  return `<section class="panel">${heading(title, label, "h2")}${content}</section>`;
}

function countryName(value) {
  return /^[A-Z]{2}$/.test(value) ? countryNames.of(value) ?? value : value;
}

function stat(title, value, note = "") {
  return `<div class="stat"><dt>${escape(title)}</dt><dd><span>${escape(value)}</span>${note ? `<small>${escape(note)}</small>` : ""}</dd></div>`;
}

function option(value, label, selected) {
  return `<option value="${escape(value)}"${selected === value ? " selected" : ""}>${escape(label)}</option>`;
}

function ranges(active, metric) {
  return `<nav class="ranges" aria-label="Date range">${[7, 30, 90].map((days) => {
    const params = new URLSearchParams({ days: String(days), countryMetric: metric });
    return `<a href="/?${escape(params)}"${days === active ? ' aria-current="page"' : ""}>${days} days</a>`;
  }).join("")}</nav>`;
}

function breakdownControls(complete, days, selectedDay, countryMetric) {
  if (!complete.length) return "";
  return `<form class="breakdown-controls" method="get" action="/">
    <input type="hidden" name="days" value="${escape(days)}">
    <label>Breakdown date (UTC)<select name="day">${complete.toReversed().map(({ day }) => option(day, formatDate(day), selectedDay)).join("")}</select></label>
    <label>Country metric<select name="countryMetric">${Object.entries(metricNames).map(([value, label]) => option(value, label, countryMetric)).join("")}</select></label>
    <button type="submit">Apply filters</button>
  </form>`;
}

function combineUsage(daily, usage) {
  const byDay = new Map();
  for (const { day, metric, value } of usage) {
    if (!byDay.has(day)) byDay.set(day, {});
    byDay.get(day)[metric] = value;
  }
  return daily.map((row) => ({ ...row, ...byDay.get(row.day) }));
}

function cohortNote(row, key, noun) {
  const size = row?.[key];
  return Number.isFinite(size) ? `Latest cohort · ${number(size)} ${noun}` : "";
}

export function renderDashboard({ daily, usage, weekly, features, countries, days, selectedDay, countryMetric, nonce }) {
  const complete = daily.filter(({ status }) => status === "complete");
  const dailyPoints = dateSeries(combineUsage(daily, usage), "day");
  const weeklyPoints = dateSeries(weekly, "week", 7);
  const latest = complete.at(-1);
  const latestUsage = dailyPoints.find(({ day }) => day === latest?.day) ?? {};
  const inactive = complete.length === 0;
  const overview = `<dl class="overview">
    ${stat("Active installations", number(latest?.dau))}
    ${stat("Files uploaded", number(latestUsage.uploads), Number.isFinite(latestUsage.uploaded_mib) ? volume(latestUsage.uploaded_mib) : "")}
    ${stat("Files downloaded", number(latestUsage.downloads), Number.isFinite(latestUsage.downloaded_mib) ? volume(latestUsage.downloaded_mib) : "")}
    ${stat("Streaming time", hours(latestUsage.streamed_minutes))}
  </dl>`;

  return `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <meta name="robots" content="noindex, nofollow">
  <title>TDrive Analytics</title>
  <style nonce="${escape(nonce)}">${styles}</style>
</head>
<body>
  <header class="mast"><div class="wrap mast-inner">
    <span class="brand">TDrive</span>
    ${inactive ? "" : `<span class="mast-rule" aria-hidden="true"></span><nav class="section-links" aria-label="Reports">
      <a href="#usage">Usage</a><a href="#breakdowns">Breakdowns</a><a href="#weekly">Weekly trends</a>
    </nav>`}
  </div></header>
  <main class="wrap">
    <div class="hero"><div><h1>Usage analytics</h1>
      ${latest ? `<p class="note">Latest finalized day <time datetime="${escape(latest.day)}">${escape(formatDate(latest.day))} UTC</time></p>` : ""}
    </div>${ranges(days, countryMetric)}</div>
    ${inactive ? `<section class="empty"><h2>No finalized reports yet</h2><p>Published statistics appear after the daily reporting window closes. Reports can arrive up to 48 hours after the UTC day ends.</p></section>` : `
    ${overview}
    ${chart("Daily active installations", dailyPoints, [series("dau", "Installations")], { prominent: true, label: "One count per installation per UTC day" })}
    <section class="group" aria-labelledby="cohorts"><div class="group-title"><h2 id="cohorts">Activation and retention</h2></div>
      <div class="cards">
        ${chart("First-day activation", dailyPoints, [series("activation_rate", "Activation rate", percent)], {
          max: 1,
          label: cohortNote(dailyPoints.findLast((row) => Number.isFinite(row.activation_rate)), "setup_count", "setups"),
          details: [series("activated_count", "Activated"), series("setup_count", "Set up")],
        })}
        ${chart("Day 7 retention", dailyPoints, [series("day7_retention_rate", "Retention rate", percent)], {
          max: 1,
          label: cohortNote(dailyPoints.findLast((row) => Number.isFinite(row.day7_retention_rate)), "day7_cohort_size", "activations"),
          details: [series("day7_returns", "Returned"), series("day7_cohort_size", "Cohort size")],
        })}
      </div>
    </section>
    <section class="group" aria-labelledby="usage"><div class="group-title"><h2 id="usage">Transfer and streaming</h2></div>
      <div class="cards">
        ${chart("Files transferred", dailyPoints, [series("uploads", "Uploaded"), series("downloads", "Downloaded")])}
        ${chart("Data transferred", dailyPoints, [series("uploaded_mib", "Uploaded", volume), series("downloaded_mib", "Downloaded", volume)])}
        ${chart("Streaming hours", dailyPoints, [series("streamed_minutes", "Streaming time", hours)])}
      </div>
    </section>
    <section class="group" aria-labelledby="breakdowns"><div class="group-title"><h2 id="breakdowns">Breakdowns</h2></div>
      ${breakdownControls(complete, days, selectedDay, countryMetric)}
      <div class="cards">
        ${rank("Most-used features", "Share of active installations", features.map(({ metric, installations, share }) => ({ name: metricNames[metric] ?? metric, value: installations, share })), "dau")}
        ${rank("Countries", metricNames[countryMetric] ?? "Active installations", countries.map(({ country, value, share }) => ({ name: countryName(country), value, share })), countryMetric)}
      </div>
    </section>
    <section class="group" aria-labelledby="weekly"><div class="group-title"><h2 id="weekly">Weekly trends</h2><p class="note">Complete UTC weeks, starting Monday</p></div>
      <div class="cards">
        ${chart("Average daily active installations", weeklyPoints, [series("average_dau", "Average daily active installations")], { key: "week" })}
        ${chart("Files transferred", weeklyPoints, [series("uploads", "Uploaded"), series("downloads", "Downloaded")], { key: "week" })}
        ${chart("Data transferred", weeklyPoints, [series("uploaded_mib", "Uploaded", volume), series("downloaded_mib", "Downloaded", volume)], { key: "week" })}
        ${chart("Streaming hours", weeklyPoints, [series("streamed_minutes", "Streaming time", hours)], { key: "week" })}
      </div>
    </section>`}
  </main>
  <footer><div class="wrap">Small groups and incomplete reporting periods are withheld. A phone and a computer count as separate installations.</div></footer>
</body></html>`;
}
