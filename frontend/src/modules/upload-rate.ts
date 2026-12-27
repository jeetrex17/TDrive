// Count only new acknowledgements. A reconnect can replay a burst of progress
// events, so never divide by the tiny interval between two adjacent events.
const WINDOW_MS = 3_000;
const MAX_GAP_MS = 30_000;
const MIN_SPAN_MS = 1_000;
const SAMPLE_MS = 250;

interface Sample {
    at: number;
    bytes: number;
}

interface UploadRate {
    samples: readonly Sample[];
    bytes: number;
    speed: number;
    timer: ReturnType<typeof setTimeout>;
    onIdle: (key: string) => void;
}

const rates = new Map<string, UploadRate>();

export function resetUploadRate(key: string): void {
    clearTimeout(rates.get(key)?.timer);
    rates.delete(key);
}

export function resetUploadRates(): void {
    for (const [key, rate] of rates) {
        resetUploadRate(key);
        rate.onIdle(key);
    }
}

export function sampleUploadRate(key: string, bytes: number, onIdle: (key: string) => void): number {
    const prev = rates.get(key);
    if (bytes <= 0 || !Number.isFinite(bytes)) return 0;
    if (prev && bytes <= prev.bytes) return prev.speed;

    const at = performance.now();
    // One anchor per quarter second bounds the window at 13 samples even
    // across many parallel files. Its first point excludes any startup backlog.
    let samples = prev?.samples ?? [];
    let speed = prev?.speed ?? 0;
    const last = samples[samples.length - 1];
    if (!last || at - last.at >= SAMPLE_MS) {
        const recent = samples.filter((sample) => at - sample.at <= WINDOW_MS);
        // A 512 KiB part can take longer than the entire window. Keep one
        // older anchor in that case so slow links still get an estimate.
        if (!recent.length && last && at - last.at <= MAX_GAP_MS) recent.push(last);
        samples = [...recent, { at, bytes }];
        const span = at - samples[0].at;
        speed = span >= MIN_SPAN_MS ? (bytes - samples[0].bytes) * 1000 / span : 0;
        if (speed < 1) speed = 0;
    }

    // An idle transfer produces no further progress events. Wake its row once
    // so the bell, Activity and Android foreground notice all drop the rate.
    const interval = speed ? samples[samples.length - 1].at - samples[samples.length - 2].at : MAX_GAP_MS;
    const idleMs = interval > WINDOW_MS ? Math.min(MAX_GAP_MS, interval * 2) : WINDOW_MS;
    clearTimeout(prev?.timer);
    const timer = setTimeout(() => {
        rates.delete(key);
        onIdle(key);
    }, idleMs);
    rates.set(key, { samples, bytes, speed, timer, onIdle });
    return speed;
}
