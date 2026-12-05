export const upsertSnapshot = `
INSERT INTO snapshots (
  day, token, sequence, country, active, setup, activated, returned,
  uploads, uploaded_mib, downloads, downloaded_mib, streamed_minutes, features
)
SELECT ?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13, ?14
WHERE NOT EXISTS (SELECT 1 FROM daily_totals WHERE day = ?1)
ON CONFLICT (day, token) DO UPDATE SET
  sequence = excluded.sequence,
  country = coalesce(snapshots.country, excluded.country),
  active = excluded.active,
  setup = excluded.setup,
  activated = excluded.activated,
  returned = excluded.returned,
  uploads = excluded.uploads,
  uploaded_mib = excluded.uploaded_mib,
  downloads = excluded.downloads,
  downloaded_mib = excluded.downloaded_mib,
  streamed_minutes = excluded.streamed_minutes,
  features = excluded.features
WHERE excluded.sequence > snapshots.sequence
  AND excluded.active >= snapshots.active
  AND excluded.setup >= snapshots.setup
  AND excluded.activated >= snapshots.activated
  AND excluded.returned >= snapshots.returned
  AND excluded.uploads >= snapshots.uploads
  AND excluded.uploaded_mib >= snapshots.uploaded_mib
  AND excluded.downloads >= snapshots.downloads
  AND excluded.downloaded_mib >= snapshots.downloaded_mib
  AND excluded.streamed_minutes >= snapshots.streamed_minutes
  AND (excluded.features & snapshots.features) = snapshots.features
RETURNING sequence
`;

export const completeDay = `
INSERT OR IGNORE INTO daily_totals
SELECT ?1, 'complete', total(active), total(setup), total(activated), total(returned)
FROM snapshots WHERE day = ?1
`;

export const aggregateUsage = `
WITH
  measures(metric, feature) AS (
    VALUES ('dau', 0), ('uploads', 0), ('uploaded_mib', 0), ('downloads', 0),
      ('downloaded_mib', 0), ('streamed_minutes', 0), ('feature_upload', 1),
      ('feature_download', 2), ('feature_gallery', 4), ('feature_streaming', 8),
      ('feature_photo_backup', 16), ('feature_shared_drive', 32), ('feature_mount', 64)
  ),
  contributions AS (
    SELECT coalesce(s.country, 'Unknown') AS country, m.metric,
      CASE m.metric
        WHEN 'dau' THEN s.active
        WHEN 'uploads' THEN s.uploads
        WHEN 'uploaded_mib' THEN s.uploaded_mib
        WHEN 'downloads' THEN s.downloads
        WHEN 'downloaded_mib' THEN s.downloaded_mib
        WHEN 'streamed_minutes' THEN s.streamed_minutes
        ELSE s.active * ((s.features & m.feature) != 0)
      END AS value
    FROM snapshots s CROSS JOIN measures m
    WHERE s.day = ?1
  ),
  groups AS MATERIALIZED (
    SELECT country, metric, sum(value) AS value, count(*) AS contributors
    FROM contributions WHERE value > 0 GROUP BY country, metric
  ),
  folded AS (
    SELECT CASE WHEN contributors >= 10 THEN country ELSE 'Other' END AS country,
      metric, sum(value) AS value, sum(contributors) AS contributors
    FROM groups GROUP BY 1, metric
  ),
  hidden_metrics AS (
    SELECT metric FROM folded WHERE country = 'Other' AND contributors < 10
  )
INSERT OR IGNORE INTO daily_usage
SELECT ?1, '', metric, sum(value), sum(contributors) FROM groups GROUP BY metric
UNION ALL
SELECT ?1, country, metric, value, contributors FROM folded
WHERE contributors >= 10 AND metric NOT IN (SELECT metric FROM hidden_metrics)
`;
