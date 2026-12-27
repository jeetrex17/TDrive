import { qrLogin, type QRLoginState } from '../ui/auth/auth-store';

const QR_WAIT_MS = 15_000;
const MAX_FRAME_LIFETIME_MS = 5 * 60_000;
const MAX_BASE64_LENGTH = 4 * Math.ceil((512 * 1024) / 3);
const IMAGE_ERROR = 'Couldn’t display the code. Try again.';

// Telegram supplies the expiry and Go owns all renewal. These timers only
// remove unusable pixels and report a stalled request to the controller.
let expiryTimer: ReturnType<typeof setTimeout> | undefined;
let deliveryTimer: ReturnType<typeof setTimeout> | undefined;
let visibleUntil = 0;
let latestExpiry = 0;
let revision = 0;
let onFailure: ((reason: string) => void) | undefined;

export function setQRPhase(phase: QRLoginState['phase'], message = ''): void {
    clearTimeout(expiryTimer);
    clearTimeout(deliveryTimer);
    revision++;
    latestExpiry = 0;
    visibleUntil = 0;
    onFailure = undefined;
    qrLogin.set({ phase, image: '', message });
}

function waitForFrame(): void {
    visibleUntil = 0;
    qrLogin.set({ phase: 'loading', image: '', message: '' });
    clearTimeout(deliveryTimer);
    deliveryTimer = setTimeout(() => onFailure?.('Can’t reach Telegram. Try again.'), QR_WAIT_MS);
}

export function startQRDisplay(failure: (reason: string) => void): void {
    setQRPhase('loading');
    onFailure = failure;
    waitForFrame();
}

export function expireQRFrame(): void {
    if (visibleUntil && visibleUntil <= Date.now()) waitForFrame();
}

// Only accept small square PNGs from the native event. Check the IHDR
// dimensions before allocating decoded pixels, even for tiny compressed data.
function isSquarePNG(value: unknown): value is string {
    if (typeof value !== 'string' || value.length < 44 || value.length > MAX_BASE64_LENGTH
        || value.length % 4 || !/^iVBORw0KGgoAAAANSUhEUg[A-Za-z0-9+/]*={0,2}$/.test(value)) return false;
    const header = Uint8Array.from(atob(value.slice(0, 32)), (char) => char.charCodeAt(0));
    const dimensions = new DataView(header.buffer);
    const width = dimensions.getUint32(16);
    return width > 0 && width <= 2048 && width === dimensions.getUint32(20);
}

export async function displayQRFrame(png: unknown, expires: unknown): Promise<void> {
    if (!onFailure) return;
    if (typeof expires !== 'number' || !Number.isSafeInteger(expires)
        || expires > Date.now() + MAX_FRAME_LIFETIME_MS) {
        onFailure(IMAGE_ERROR);
        return;
    }
    if (expires <= Date.now() || expires < latestExpiry) return;
    if (!isSquarePNG(png)) {
        onFailure(IMAGE_ERROR);
        return;
    }

    const frame = ++revision;
    latestExpiry = expires;
    const image = new Image();
    image.src = 'data:image/png;base64,' + png;
    try {
        await image.decode();
    } catch {
        if (frame === revision) onFailure?.(IMAGE_ERROR);
        return;
    }
    if (frame !== revision || expires <= Date.now()) return;
    clearTimeout(deliveryTimer);
    clearTimeout(expiryTimer);
    visibleUntil = expires;
    expiryTimer = setTimeout(expireQRFrame, expires - Date.now());
    qrLogin.set({ phase: 'ready', image: image.src, message: '' });
}
