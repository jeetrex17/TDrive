# TDrive analytics

The collector Worker accepts daily usage snapshots at `POST /v1/snapshot` and exposes no read route. A separate dashboard Worker reads the aggregate reporting views and renders charts behind Cloudflare Access.

The installation token rotates daily. The Worker assigns an approximate country from Cloudflare’s request metadata on the first valid same-day interactive snapshot. The network rate limiter receives a keyed digest that changes daily. D1 stores neither the IP nor the limiter digest. Request logs, tracing, preview URLs, and Logpush are disabled.

## Local verification

Use a Node version supported by the pinned Cloudflare CLI. Run these from this directory:

```sh
npm ci
npm test
npm run build
npx cf d1 migrations apply 00000000-0000-4000-8000-000000000000 --local
```

For an HTTP smoke test, generate a local limiter secret and start the development runtime:

```sh
(umask 077; openssl rand -hex 32 | sed 's/^/LIMITER_SECRET=/' > .dev.vars)
TDRIVE_ANALYTICS_COLLECT=on npm run dev
```

The example UUID selects a local database. The contract tests use synthetic country fixtures.

## Deploy on Workers Free

Use an account on **Workers Free**. Register the included `workers.dev` hostname, create a dedicated D1 database, and supply its UUID as `TDRIVE_ANALYTICS_D1_ID`. The plan requires no paid add-ons. [Workers quotas](https://developers.cloudflare.com/workers/platform/limits/) · [D1 pricing](https://developers.cloudflare.com/d1/platform/pricing/)

```sh
npx cf d1 create --name tdrive-analytics
export TDRIVE_ANALYTICS_D1_ID='<REAL_D1_UUID>'
npx cf d1 migrations apply "$TDRIVE_ANALYTICS_D1_ID"
npx cf deploy --no-provision --secrets-file '<PRIVATE_SECRETS_FILE>'
```

The private secrets file is stored outside the repository and defines `LIMITER_SECRET` as at least 32 random characters. This deployment leaves ingestion off. Verify the plan, database migration, production observability settings, and approved-release disclosure before enabling real collection. Deploy again with the same D1 ID and `TDRIVE_ANALYTICS_COLLECT=on` to enable ingestion. Use `off` and redeploy to stop ingestion while keeping scheduled expiry running.

The GitHub release workflow embeds the endpoint into direct desktop, CLI, and signed Android APK builds when the repository variable `TDRIVE_ANALYTICS_ENDPOINT` contains the deployed HTTPS `workers.dev` URL. Leave this variable empty until that distribution scope is approved. Local builds and store workflows do not set the variable. For a local build against the development collector, use `go build -ldflags '-X TDrive/backend/analytics.Endpoint=http://127.0.0.1:8787'` from the repository root. iOS ignores an embedded analytics endpoint.

## Reporting and retention

### Private dashboard

The dashboard uses the same D1 database as the collector. One Cloudflare account on Workers Free and Cloudflare Zero Trust Free covers both Workers. You can use the included `workers.dev` hostname. [Workers hostname](https://developers.cloudflare.com/workers/configuration/routing/workers-dev/) · [Cloudflare Access plans](https://www.cloudflare.com/sase/products/access/)

1. Create and migrate the collector database as above. Run `npm ci` and `npm run build:dashboard` from `infra/analytics` to verify both the dashboard source and deployment configuration build locally.
2. From `infra/analytics`, set `TDRIVE_ANALYTICS_D1_ID` to the same real database UUID and run `npx cf deploy --mode dashboard --no-provision`. The Worker denies all requests until it receives a trusted Cloudflare Access context matching its configured audience.
3. In Cloudflare, open the dashboard Worker’s **Access** tab and select **Protect this Worker behind Access → All traffic**. In Zero Trust, edit the resulting Access application and allow only the email addresses that should see the stats. Leave the collector outside this policy. Copy the dashboard application’s **Application Audience (AUD)** value. [Cloudflare Access for Workers](https://developers.cloudflare.com/workers/configuration/cloudflare-access/)
4. Run the same dashboard deploy command with the database ID and `TDRIVE_DASHBOARD_ACCESS_AUD` set to that AUD. Keep preview URLs disabled. In a signed-out browser, confirm the URL prompts for Access and does not return analytics. Sign in with an allowed email and verify that the charts load.
5. Bookmark `https://tdrive-analytics-dashboard.<your-subdomain>.workers.dev`. Use the date range and day controls to see activity, activation, retention, transfer volume, streaming time, top features, and country breakdowns. Fresh deployments will show empty states until finalized aggregates exist.

The dashboard reads only the privacy-filtered views below. Dashboard responses are private and non-cacheable, with no third-party scripts, analytics, or fonts. Cloudflare Access authenticates dashboard viewers separately from TDrive usage reporting.

### D1 console queries

Use these aggregate views for dashboard queries and exports:

```sql
SELECT * FROM dashboard_daily ORDER BY day DESC LIMIT 30;
SELECT * FROM dashboard_usage ORDER BY day DESC, metric LIMIT 150;
SELECT * FROM dashboard_weekly ORDER BY week DESC LIMIT 12;
SELECT * FROM dashboard_country ORDER BY day DESC, metric, value DESC LIMIT 250;
SELECT * FROM dashboard_features ORDER BY day DESC, installations DESC LIMIT 200;
```

Day 7 reports contain the current token and a return flag. The app checks the locally stored activation date. The server compares aggregate cohorts, with no cross-day token join. The weekly activity chart shows average DAU for complete weeks. Small groups and measurements that could reveal them through subtraction are suppressed. Geography is approximate and limited to usage. Activation and retention are global.

Late reports are accepted until 48 hours after day end. Scheduled maintenance rolls up settled days, removes detailed rows, and expires unmatched detail independently after 72 hours. It keeps aggregate rows for up to 365 days. D1 Free Time Travel can keep deleted data for up to seven further days. Apply expiry after a restore before reading data or re-enabling ingestion. If quotas or downtime cause known gaps, mark the affected days incomplete in the private reporting process. [D1 Time Travel](https://developers.cloudflare.com/d1/reference/time-travel/)
