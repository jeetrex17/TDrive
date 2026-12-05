import { bindings, defineConfig, triggers } from "cf/config";

import * as collector from "./collector.mjs" with { type: "cf-worker" };
import * as dashboard from "./dashboard/worker.mjs" with { type: "cf-worker" };

export default defineConfig(({ mode }) => {
  const workerDefaults = {
    compatibilityDate: "2026-11-20",
    workersDev: true,
    previewUrls: false,
    logpush: false,
    observability: {
      enabled: false,
      logs: { enabled: false, invocationLogs: false, persist: false },
      traces: { enabled: false, persist: false },
      issues: { enabled: false },
    },
  };
  const DB = bindings.d1({
    name: "tdrive-analytics",
    id: process.env.TDRIVE_ANALYTICS_D1_ID ?? "00000000-0000-4000-8000-000000000000",
  });

  if (mode === "dashboard") {
    return {
      worker: {
        ...workerDefaults,
        name: "tdrive-analytics-dashboard",
        entrypoint: dashboard,
        env: {
          DB,
          DASHBOARD_ACCESS_AUD: bindings.text(process.env.TDRIVE_DASHBOARD_ACCESS_AUD ?? ""),
        },
      },
    };
  }

  return {
    worker: {
      ...workerDefaults,
      name: "tdrive-analytics",
      entrypoint: collector,
      triggers: [triggers.scheduled({ schedule: "*/30 * * * *" })],
      env: {
        DB,
        COLLECT: bindings.text(process.env.TDRIVE_ANALYTICS_COLLECT === "on" ? "on" : "off"),
        LIMITER_SECRET: bindings.secret(),
        LIMITER: bindings.rateLimit({ namespace: "601723", simple: { limit: 60, period: 60 } }),
      },
    },
  };
});
