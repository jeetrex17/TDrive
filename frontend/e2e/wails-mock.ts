import { readFileSync, readdirSync } from 'node:fs';
import { join } from 'node:path';
import { expect, test as base, type Page, type ConsoleMessage } from '@playwright/test';

type MockOutcome =
    | { kind: 'resolve'; value: unknown; delayMs: number }
    | { kind: 'reject'; message: string; delayMs: number }
    | { kind: 'deferred'; key: string; value: unknown }
    | { kind: 'return'; value: unknown }
    | { kind: 'echo'; event: string; value: unknown };

export type MockPlan =
    | MockOutcome
    | { kind: 'galleryPage'; count: number; template: Record<string, unknown> }
    | { kind: 'byFirstArg'; values: Record<string, MockPlan>; fallback: MockPlan };

export interface MockCall {
    method: string;
    args: unknown[];
    state: 'pending' | 'fulfilled' | 'rejected' | 'returned';
}

interface BrowserMock {
    calls: MockCall[];
    unexpectedCalls: string[];
    emit: (eventName: string, ...args: unknown[]) => void;
    setPlan: (method: string, plan: MockPlan) => void;
    release: (key: string) => void;
}

declare global {
    interface Window {
        __wailsMock: BrowserMock;
    }
}

export function resolves(value: unknown, delayMs = 0): MockPlan {
    return { kind: 'resolve', value, delayMs };
}

/** Hold a response until the journey has established the competing user action. */
export function deferred(key: string, value: unknown): MockPlan {
    return { kind: 'deferred', key, value };
}

export function rejects(message: string, delayMs = 0): MockPlan {
    return { kind: 'reject', message, delayMs };
}

export function returnsSynchronously(value: unknown): MockPlan {
    return { kind: 'return', value };
}

/** Resolve, then emit event with the call's own arguments, as the backend
 * answers FlushEvents. */
export function echoesAsEvent(event: string, value: unknown = null): MockPlan {
    return { kind: 'echo', event, value };
}

export function byFirstArg(values: Record<string, MockPlan>, fallback: MockPlan = resolves(null)): MockPlan {
    return { kind: 'byFirstArg', values, fallback };
}

/** Generate one page at the wire boundary so scale tests do not inject a full
 * 100k metadata array into the app under test. */
export function galleryPage(count: number, template: Record<string, unknown>): MockPlan {
    return { kind: 'galleryPage', count, template };
}

const MOCK_IMAGE_CAPABILITY = 'mock-original-image';

const DEFAULT_METHODS: Record<string, MockPlan> = {
    AppVersion: resolves({ version: '0.0.0-test', os: 'test', arch: 'test' }),
    CheckForUpdate: resolves({ phase: 'up_to_date', current_version: '0.0.0-test' }),
    CheckLoginStatus: resolves(true),
    CheckSystemStatus: resolves('READY'),
    WaitForBackendReady: resolves(null),
    PendingNotice: resolves(""),
    DriveNavigated: resolves(null),
    EncryptionStatus: resolves({
        available: true,
        password_set: false,
        password_remembered: false,
        hint: '',
    }),
    BiometricStatus: resolves({ available: false, enrolled: false, kind: 'biometric', reason: 'unsupported' }),
    GetAllFsMsgIDs: resolves([]),
    GetFileList: resolves([]),
    GetFileSortPreference: resolves(null),
    SetFileSortPreference: resolves(null),
    GetPhotoBackupState: resolves({ settings: { enabled: false }, sources: [], status: { phase: 'idle' } }),
    ListResumableUploads: resolves([]),
    ListResumableDownloads: resolves({ result: { ok: true }, jobs: [] }),
    GetFolderContents: resolves({ folders: [], files: [] }),
    GetFolderStats: resolves([]),
    GetStorageUsed: resolves(0),
    GetCacheLocation: resolves({ directory: '/home/test/.cache/TDrive', base: '' }),
    GetCacheLocationStartupIssue: resolves(''),
    SelectCacheLocation: resolves({ directory: '', base: '' }),
    UseDefaultCacheLocation: resolves(null),
    OpenCacheLocation: resolves(null),
    GetCacheUsage: resolves({
        directory: '/home/test/.cache/TDrive',
        categories: [
            { category: 'thumbnails', bytes: 52428800, files: 400, clearable: true },
            { category: 'updates', bytes: 0, files: 0, clearable: true },
            { category: 'temporary', bytes: 0, files: 0, clearable: true },
            { category: 'photo-backup', bytes: 0, files: 0, clearable: false },
            { category: 'mount', bytes: 0, files: 0, clearable: false },
            { category: 'other', bytes: 0, files: 0, clearable: false },
        ],
        total_bytes: 52428800,
        free_bytes: 107374182400,
        low_space: false,
        thumbnail_limit_bytes: 1073741824,
        truncated: false,
    }),
    ClearCache: resolves({ category: 'thumbnails', files: 400, bytes: 52428800 }),
    GetCacheMaintenance: resolves({ thumbnail_limit_bytes: 0, default_thumbnail_limit_bytes: 1073741824, max_age_days: 0, clear_on_logout: false }),
    SetCacheMaintenance: resolves({ thumbnail_limit_bytes: 0, default_thumbnail_limit_bytes: 1073741824, max_age_days: 0, clear_on_logout: false }),
    TestCacheLocation: resolves({ directory: '/home/test/.cache/TDrive', ok: true, write_mbps: 500, read_mbps: 1200, free_bytes: 107374182400, low_space: false, probe_size_bytes: 8388608 }),
    RestartApp: resolves(null),
    CopyThumbnailsToSelectedLocation: resolves({ files: 0, bytes: 0, skipped: 0 }),
    GetStagingLocation: resolves({ base: '', directory: '', pending_restart: false, free_bytes: -1 }),
    SelectStagingLocation: resolves({ base: '', directory: '', pending_restart: false, free_bytes: -1 }),
    UseDefaultStagingLocation: resolves({ base: '', directory: '', pending_restart: false, free_bytes: -1 }),
    GetStorageDiagnostics: resolves({ text: 'TDrive storage diagnostics', portable: false }),
    GetGalleryStorage: resolves({ cache_bytes: 1024, cache_limit: 268435456, cache_entries: 1, catalog_bytes: 2048 }),
    ClearGalleryCache: resolves({ cache_bytes: 0, cache_limit: 268435456, cache_entries: 0, catalog_bytes: 2048 }),
    GetUpdateState: resolves({ phase: 'idle', current_version: '0.0.0-test' }),
    PauseUploads: resolves(null),
    ResumeUploads: resolves(null),
    FlushEvents: echoesAsEvent('events_flushed'),
    ListChannels: resolves([
        {
            id: 1,
            title: 'Personal',
            kind: 'personal',
            is_active: true,
            invite_link: '',
        },
    ]),
    // The sidebar lists added Telegram channels from local metadata at startup.
    ListConnectedChannelSources: resolves([]),
    ListSourceGroups: resolves({ groups: [], assignments: [] }),
    // Activity loads copy operations at startup.
    ListCopies: resolves([]),
    ListChannelSourceCandidates: resolves([]),
    ResolvePublicChannelSource: rejects('Public channel link is required'),
    ChannelSourcePhoto: resolves(''),
    ListMedia: resolves([]),
    ListMediaFolders: resolves([]),
    GetMediaTimeline: resolves({ channel_id: 1, generation: 'test', total_count: 0, page_size: 128, buckets: [], anchors: [] }),
    OpenGalleryImages: resolves({ token: crypto.randomUUID(), base_url: '/mock-renditions', channel_id: 1 }),
    CloseGalleryImages: resolves(null),
    OpenOriginalImage: resolves({ token: MOCK_IMAGE_CAPABILITY, url: 'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAusB9Y9ZcsQAAAAASUVORK5CYII=', thumbnail_url: '', hls_url: '', name: 'photo.png', kind: 'image', mime_type: 'image/png', supports_range: true, info: { channel_id: 1, file_id: 1, revision: 1, name: 'photo.png', stored_size: 68, plaintext_size: 68, encrypted: false, multipart: false } }),
    CloseMedia: resolves(null),
    ListPendingJoins: resolves([]),
    Me: resolves({ user_id: 7, display_name: 'Test User', username: 'test', photo_base64: '' }),
    MountDrive: resolves({
        result: { ok: true },
        mount: { mounted: true, phase: 'mounted', label: 'Tdrive personal' },
    }),
    MountDrives: resolves({
        result: { ok: true },
        mount: { mounted: true, phase: 'mounted', label: 'Tdrive' },
    }),
    MountStatus: resolves({ mounted: false, phase: 'idle', label: 'Tdrive personal' }),
    GetMountDriveLetter: resolves({ available: false, letter: 'T:' }),
    SetMountDriveLetter: resolves({ available: false, letter: 'T:' }),
    GetMountEncryptNewFiles: resolves(true),
    SetMountEncryptNewFiles: resolves(null),
    MyUserID: resolves(7),
    PreparePersonalDrive: resolves({ status: 'ready', active_channel_id: '1' }),
    ResolveUsernames: resolves({}),
    // Browser shells have no native insets, keyboard observer or immersive mode.
    SafeAreaInsets: resolves({ top: 0, right: 0, bottom: 0, left: 0 }),
    SetKeyboardWatch: resolves(null),
    SetImmersive: resolves(null),
    SetFileDropEnabled: resolves(null),
    SyncChannel: resolves(null),
    // URL import applies the saved speed limit before every queue run.
    SetURLImportSpeedLimit: resolves(null),
};

// The generated bindings call `$Call.ByID(<numeric id>, ...args)` for every
// bound Go method — there is no name in the wire request. Recover the
// id -> method name mapping straight from the generated sources instead of
// hand-copying ~100 numbers, so this stays correct across regenerations.
//
// Every service gets its own module (app.ts, driveservice.ts, mediaservice.ts,
// ...), so the whole directory is scanned rather than one file. Scanning only
// app.ts is how OpenMedia and PreparePersonalDrive silently stopped being
// mockable when services were split. Unknown IDs now fail the journey.
const BINDINGS_DIR = join(__dirname, '../bindings/TDrive/internal/app');
const GENERATED_MODEL_MODULES = new Set(['index.ts', 'models.ts']);

function loadMethodIdsByName(): Record<string, number> {
    const ids: Record<string, number> = {};
    const modules = readdirSync(BINDINGS_DIR)
        .filter((name) => name.endsWith('.ts') && !GENERATED_MODEL_MODULES.has(name));
    for (const moduleName of modules) {
        const source = readFileSync(join(BINDINGS_DIR, moduleName), 'utf8');
        const functionPattern = /^export function (\w+)\(/gm;
        let match: RegExpExecArray | null;
        while ((match = functionPattern.exec(source)) !== null) {
            const name = match[1];
            const bodyStart = source.indexOf('{', match.index);
            const bodyEnd = source.indexOf('\n}', bodyStart);
            const body = source.slice(bodyStart, bodyEnd === -1 ? source.length : bodyEnd);
            const idMatch = /\$Call\.ByID\((\d+)/.exec(body);
            if (idMatch) ids[name] = Number(idMatch[1]);
        }
    }
    return ids;
}

function methodNamesById(): Record<string, string> {
    const byName = loadMethodIdsByName();
    const byId: Record<string, string> = {};
    for (const [name, id] of Object.entries(byName)) byId[String(id)] = name;
    return byId;
}

export interface WailsMockHandle {
    calls(method?: string): Promise<MockCall[]>;
    emit(eventName: string, ...args: unknown[]): Promise<void>;
    setPlan(method: string, plan: MockPlan): Promise<void>;
    release(key: string): Promise<void>;
}

export interface BootOptions {
    /**
     * Where to land, relative to the dev server. The app reads its platform
     * from the query string (`?mobile=ios`), which is how a desktop browser
     * gets to drive a phone build's branches.
     */
    url?: string;
}

export async function bootTDrive(
    page: Page,
    methodOverrides: Record<string, MockPlan> = {},
    options: BootOptions = {},
): Promise<WailsMockHandle> {
    const methods = { ...DEFAULT_METHODS, ...methodOverrides };
    // Older journeys supply a complete timeline; reuse it for both new phases.
    methods.GetMediaTimelineSummary ??= methods.GetMediaTimeline;
    methods.GetMediaTimelineAnchors ??= methods.GetMediaTimeline;
    const methodNameById = methodNamesById();

    // A plan for a method the bindings do not export can never fire, and the
    // symptom is remote from the cause: the app just receives an empty
    // success. Fail here, naming the method, rather than in some assertion
    // three screens later.
    const boundNames = new Set(Object.values(methodNameById));
    const unbound = Object.keys(methods).filter((name) => !boundNames.has(name));
    if (unbound.length > 0) {
        throw new Error(
            `wails-mock: no generated binding for ${unbound.join(', ')}. `
            + 'Renamed, unbound, or are the bindings stale?',
        );
    }

    await page.addInitScript(({ configuredMethods, methodNameById: idToName }: {
        configuredMethods: Record<string, MockPlan>;
        methodNameById: Record<string, string>;
    }) => {
        let plans = configuredMethods;
        const calls: MockCall[] = [];
        const unexpectedCalls: string[] = [];
        const pendingResponses = new Map<string, Array<() => void>>();

        const selectPlan = (plan: MockPlan, args: unknown[]): MockOutcome => {
            if (plan.kind === 'byFirstArg') {
                return selectPlan(plan.values[String(args[0])] ?? plan.fallback, args);
            }
            if (plan.kind === 'galleryPage') {
                const start = Number(args[0]);
                return { kind: 'resolve', delayMs: 0, value: {
                    generation: 'test', start_index: start, next_cursor: '',
                    items: Array.from({ length: Math.max(0, Math.min(128, plan.count - start)) }, (_, offset) => ({
                        ...plan.template, name: `photo-${start + offset}.jpg`, msg_id: 1000 + start + offset,
                        revision: 1, content_msg_id: 1000 + start + offset, content_hash: '',
                    })),
                } };
            }
            return plan;
        };

        // Wails v3 bound methods always go over the wire as a JSON POST to
        // /wails/runtime; there is no injected window.go/window.runtime
        // object anymore. Intercept that one endpoint instead.
        const RUNTIME_PATH = '/wails/runtime';
        const originalFetch = window.fetch.bind(window);

        const jsonResponse = (status: number, body: unknown): Response => new Response(JSON.stringify(body === undefined ? null : body), {
            status,
            headers: { 'Content-Type': 'application/json' },
        });

        const unexpected = (message: string): Promise<Response> => {
            const detail = `wails-mock: ${message}`;
            unexpectedCalls.push(detail);
            console.error(detail);
            return Promise.resolve(jsonResponse(500, { message: detail, kind: 'RuntimeError' }));
        };
        // Explicit native housekeeping only. Dialogs and other platform actions
        // need their own simulated outcomes before a browser test can assert them.
        const ignoredRuntimeCalls = new Set([
            '3:0', // Events.Emit
            '6:7', '6:13', '6:41', // Window.Fullscreen, IsFullscreen, UnFullscreen
            '6:26', // Window.SetBackgroundColour
            '8:0', '8:1', '8:2', // System.IsDarkMode, Environment, Capabilities
            '9:0', // Browser.OpenURL
            '10:0', // CancelCall.CancelMethod
        ]);

        window.fetch = ((input: RequestInfo | URL, init?: RequestInit) => {
            const url = typeof input === 'string' || input instanceof URL ? input : input.url;
            const method = init?.method ?? (input instanceof Request ? input.method : 'GET');
            let pathname = '';
            try {
                pathname = new URL(url, window.location.origin).pathname;
            } catch {
                pathname = '';
            }
            if (pathname !== RUNTIME_PATH || method !== 'POST' || typeof init?.body !== 'string') {
                return originalFetch(input, init);
            }

            let body: { object?: number; method?: number; args?: Record<string, unknown> };
            try {
                body = JSON.parse(init.body);
            } catch {
                return originalFetch(input, init);
            }

            // Clipboard.Text: browser journeys start with an empty clipboard,
            // so the URL import dialog has nothing to offer from it.
            if (body.object === 1 && body.method === 1) {
                return Promise.resolve(jsonResponse(200, ''));
            }
            if (body.object !== 0) {
                return ignoredRuntimeCalls.has(`${body.object}:${body.method}`)
                    ? Promise.resolve(jsonResponse(200, {}))
                    : unexpected(`unconfigured runtime call ${body.object}:${body.method}`);
            }
            const callArgs = body.args;
            if (callArgs == null || typeof callArgs !== 'object' || !('call-id' in callArgs)) {
                return unexpected('malformed application call');
            }

            const methodID = typeof callArgs.methodID === 'number' ? callArgs.methodID : undefined;
            const methodName = methodID !== undefined
                ? idToName[String(methodID)]
                : (typeof callArgs.methodName === 'string' ? callArgs.methodName : undefined);
            if (!methodName) return unexpected(`unknown application method ID ${methodID}`);
            if (!plans[methodName]) return unexpected(`no plan for ${methodName}`);

            const args = Array.isArray(callArgs.args) ? callArgs.args : [];
            const plan = selectPlan(plans[methodName], args);
            const call: MockCall = { method: methodName, args, state: 'pending' };
            calls.push(call);

            if (plan.kind === 'return') {
                call.state = 'returned';
                return Promise.resolve(jsonResponse(200, plan.value));
            }

            if (plan.kind === 'echo') {
                call.state = 'fulfilled';
                window.setTimeout(() => window.__wailsMock.emit(plan.event, ...args), 0);
                return Promise.resolve(jsonResponse(200, plan.value));
            }

            if (plan.kind === 'reject') {
                const respond = () => {
                    call.state = 'rejected';
                    return jsonResponse(500, { message: plan.message, kind: 'RuntimeError' });
                };
                if (plan.delayMs === 0) return Promise.resolve(respond());
                return new Promise<Response>((resolve) => {
                    window.setTimeout(() => resolve(respond()), plan.delayMs);
                });
            }

            const respond = () => {
                call.state = 'fulfilled';
                return jsonResponse(200, plan.value);
            };
            if (plan.kind === 'deferred') {
                return new Promise<Response>((resolve) => {
                    const pending = pendingResponses.get(plan.key) ?? [];
                    pendingResponses.set(plan.key, [...pending, () => resolve(respond())]);
                });
            }
            if (plan.delayMs === 0) return Promise.resolve(respond());
            return new Promise<Response>((resolve) => {
                window.setTimeout(() => resolve(respond()), plan.delayMs);
            });
        }) as typeof window.fetch;

        // Go injects window._wails.environment (via an inline script before
        // the app bundle loads) in every real webview; its presence is what
        // the frontend's gateway-readiness check looks for.
        window._wails = window._wails || {};
        window._wails.environment = { OS: 'test', Arch: 'test', Debug: true };

        window.__wailsMock = {
            calls,
            unexpectedCalls,
            release(key) {
                const pending = pendingResponses.get(key);
                if (!pending?.length) throw new Error(`wails-mock: no pending response for ${key}`);
                pendingResponses.delete(key);
                pending.forEach((respond) => respond());
            },
            setPlan(method, plan) {
                if (!Object.values(idToName).includes(method)) {
                    throw new Error(`wails-mock: no generated binding for ${method}`);
                }
                plans = { ...plans, [method]: plan };
            },
            emit(eventName: string, ...args: unknown[]) {
                // @wailsio/runtime's events module always wires up this hook
                // (window._wails.dispatchWailsEvent) once it loads — the same
                // entry point Go's native side uses to deliver real events.
                const wails = window._wails as unknown as {
                    dispatchWailsEvent?: (event: { name: string; data: unknown }) => void;
                };
                wails.dispatchWailsEvent?.({ name: eventName, data: args });
            },
        };
    }, { configuredMethods: methods, methodNameById });

    await page.goto(options.url ?? '/');

    return {
        release: (key: string) => page.evaluate((name) => window.__wailsMock.release(name), key),
        setPlan: (method: string, plan: MockPlan) => page.evaluate(
            ([name, nextPlan]) => window.__wailsMock.setPlan(name, nextPlan),
            [method, plan] as const,
        ),
        calls: (method?: string) => page.evaluate((name) => {
            const calls = window.__wailsMock.calls;
            return name ? calls.filter((call) => call.method === name) : calls;
        }, method),
        emit: (eventName: string, ...args: unknown[]) => page.evaluate(
            ([name, eventArgs]) => window.__wailsMock.emit(name, ...eventArgs),
            [eventName, args] as const,
        ),
    };
}

type HarnessFixtures = {
    pageErrors: string[];
};

export const test = base.extend<HarnessFixtures>({
    pageErrors: [async ({ page }, use) => {
        const errors: string[] = [];
        // Capture outside the page so navigation or closing cannot erase failures.
        const unexpected: string[] = [];
        const recordMockError = (message: ConsoleMessage) => {
            if (message.type() === 'error' && message.text().startsWith('wails-mock:')) {
                unexpected.push(message.text());
            }
        };
        page.on('console', recordMockError);
        const record = (error: Error) => errors.push(error.stack ?? error.message);
        page.on('pageerror', record);
        await use(errors);
        page.off('pageerror', record);
        page.off('console', recordMockError);
        expect(errors, 'uncaught browser errors').toEqual([]);
        expect(unexpected, 'unexpected Wails calls need explicit mock plans').toEqual([]);
    }, { auto: true }],
});

export { expect };
