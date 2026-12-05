CREATE TABLE IF NOT EXISTS snapshots (
    day TEXT NOT NULL,
    token TEXT NOT NULL,
    sequence INTEGER NOT NULL,
    country TEXT,
    active INTEGER NOT NULL,
    setup INTEGER NOT NULL,
    activated INTEGER NOT NULL,
    returned INTEGER NOT NULL,
    uploads INTEGER NOT NULL,
    uploaded_mib INTEGER NOT NULL,
    downloads INTEGER NOT NULL,
    downloaded_mib INTEGER NOT NULL,
    streamed_minutes INTEGER NOT NULL,
    features INTEGER NOT NULL,
    PRIMARY KEY (day, token)
) STRICT, WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS daily_totals (
    day TEXT PRIMARY KEY,
    status TEXT NOT NULL CHECK (status IN ('complete', 'incomplete')),
    dau INTEGER,
    setup_count INTEGER,
    activated_count INTEGER,
    returned_count INTEGER
) STRICT, WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS daily_usage (
    day TEXT NOT NULL,
    country TEXT NOT NULL,
    metric TEXT NOT NULL,
    value INTEGER,
    contributors INTEGER,
    PRIMARY KEY (day, country, metric)
) STRICT, WITHOUT ROWID;

CREATE VIEW IF NOT EXISTS dashboard_daily AS
WITH cohorts AS (
    SELECT d.*, later.returned_count AS day7_returns,
        d.status = 'complete' AND d.setup_count >= 10
            AND (d.activated_count = 0 OR d.activated_count >= 10)
            AND (d.setup_count - d.activated_count = 0 OR d.setup_count - d.activated_count >= 10)
            AS activation_visible,
        d.status = 'complete' AND later.status = 'complete'
            AND d.activated_count >= 10 AND later.returned_count <= d.activated_count
            AND (later.returned_count = 0 OR later.returned_count >= 10)
            AND (d.activated_count - later.returned_count = 0
                 OR d.activated_count - later.returned_count >= 10)
            AS retention_visible,
        CASE WHEN d.status = 'complete' AND later.status = 'complete'
             AND later.returned_count <= d.activated_count THEN 1
             WHEN later.day IS NOT NULL THEN 0 END AS day7_complete
    FROM daily_totals d
    LEFT JOIN daily_totals later ON later.day = date(d.day, '+7 days')
)
SELECT day, status, CASE WHEN status = 'complete' THEN dau END AS dau,
    CASE WHEN status = 'complete' AND setup_count >= 10 THEN setup_count END AS setup_count,
    CASE WHEN activation_visible THEN activated_count END AS activated_count,
    CASE WHEN activation_visible THEN 1.0 * activated_count / setup_count END AS activation_rate,
    CASE WHEN activation_visible AND retention_visible THEN day7_returns END AS day7_returns,
    CASE WHEN activation_visible AND retention_visible
         THEN 1.0 * day7_returns / activated_count END AS day7_retention_rate,
    CASE WHEN activation_visible AND retention_visible THEN activated_count END AS day7_cohort_size,
    day7_complete
FROM cohorts;

CREATE VIEW IF NOT EXISTS dashboard_usage AS
SELECT u.day, u.metric, u.value, u.contributors
FROM daily_usage u JOIN daily_totals d ON d.day = u.day AND d.status = 'complete'
WHERE u.country = '' AND u.metric IN ('uploads', 'uploaded_mib', 'downloads', 'downloaded_mib', 'streamed_minutes')
    AND u.contributors >= 10;

CREATE VIEW IF NOT EXISTS dashboard_features AS
SELECT u.day, u.metric, u.value AS installations, 1.0 * u.value / d.dau AS share
FROM daily_usage u JOIN daily_totals d ON d.day = u.day
WHERE d.status = 'complete' AND u.country = '' AND u.metric LIKE 'feature_%' AND u.contributors >= 10;

CREATE VIEW IF NOT EXISTS dashboard_country AS
SELECT u.day, u.country, u.metric, u.value, u.contributors,
    CASE WHEN u.metric = 'dau' THEN 1.0 * u.value / d.dau
         WHEN u.metric LIKE 'feature_%' AND u.country NOT IN ('Other', 'Unknown')
         THEN 1.0 * u.value / country_dau.value END AS share
FROM daily_usage u
JOIN daily_totals d USING (day)
LEFT JOIN daily_usage country_dau
    ON country_dau.day = u.day AND country_dau.country = u.country AND country_dau.metric = 'dau'
WHERE d.status = 'complete' AND u.country != '' AND u.contributors >= 10;

CREATE VIEW IF NOT EXISTS dashboard_weekly AS
WITH weeks AS (
    SELECT date(day, '-6 days', 'weekday 1') AS week, avg(dau) AS average_dau
    FROM daily_totals WHERE status = 'complete'
    GROUP BY week HAVING count(*) = 7
), usage AS (
    SELECT date(day, '-6 days', 'weekday 1') AS week, metric, sum(value) AS value
    FROM daily_usage
    WHERE country = '' AND metric IN ('uploads', 'uploaded_mib', 'downloads', 'downloaded_mib', 'streamed_minutes')
    GROUP BY week, metric HAVING min(contributors) >= 10
)
SELECT w.week, w.average_dau,
    max(CASE WHEN metric = 'uploads' THEN value END) AS uploads,
    max(CASE WHEN metric = 'uploaded_mib' THEN value END) AS uploaded_mib,
    max(CASE WHEN metric = 'downloads' THEN value END) AS downloads,
    max(CASE WHEN metric = 'downloaded_mib' THEN value END) AS downloaded_mib,
    max(CASE WHEN metric = 'streamed_minutes' THEN value END) AS streamed_minutes
FROM weeks w LEFT JOIN usage u ON u.week = w.week
GROUP BY w.week, w.average_dau;
