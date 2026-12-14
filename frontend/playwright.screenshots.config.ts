import { defineConfig, devices } from '@playwright/test';

// Review screenshots for every page and surface, written to
// docs/screenshots/pr-217/. Run separately from the regular suite:
//   npx playwright test --config playwright.screenshots.config.ts
// The regular config never picks these up: its default testMatch only takes
// *.spec.ts / *.test.ts, and these files are named *.capture.ts.
const inCI = Boolean(process.env.CI);

export default defineConfig({
    testDir: './e2e/screenshots',
    testMatch: '**/*.capture.ts',
    fullyParallel: false,
    forbidOnly: inCI,
    retries: 0,
    workers: 1,
    timeout: 30_000,
    expect: { timeout: 5_000 },
    outputDir: 'test-results-screenshots',
    reporter: inCI ? [['github'], ['list']] : 'list',
    use: {
        baseURL: 'http://127.0.0.1:4173',
        screenshot: 'only-on-failure',
        trace: 'retain-on-failure',
        video: 'off',
        contextOptions: { reducedMotion: 'reduce' },
    },
    projects: [
        {
            name: 'chromium',
            use: {
                ...devices['Desktop Chrome'],
                viewport: { width: 1440, height: 900 },
            },
        },
    ],
    webServer: {
        command: 'npm run build && npm run preview -- --host 127.0.0.1 --port 4173',
        url: 'http://127.0.0.1:4173',
        reuseExistingServer: !inCI,
        timeout: 120_000,
    },
});
