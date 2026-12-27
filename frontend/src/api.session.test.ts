import { describe, expect, it, vi } from 'vitest';

const bindings = vi.hoisted(() => ({
    CheckSessionState: vi.fn(),
    CancelLogin: vi.fn(),
}));
vi.mock('../bindings/TDrive/internal/app/app', () => bindings);

import { cancelLogin, checkSessionState } from './api/session';

describe('native login status boundary', () => {
    it.each(['authorized', 'signed_out', 'legacy', 'restart_required'])('distinguishes a confirmed %s session state', async (state) => {
        bindings.CheckSessionState.mockResolvedValueOnce(state);
        await expect(checkSessionState()).resolves.toBe(state);
    });

    it('never turns an unknown session response into a sign-out', async () => {
        bindings.CheckSessionState.mockResolvedValueOnce(false);
        await expect(checkSessionState()).rejects.toThrow('Could not confirm');
    });

    it('keeps unresolved remote revocation distinct from cancellation', async () => {
        bindings.CancelLogin.mockResolvedValueOnce('review');
        await expect(cancelLogin('local-attempt')).resolves.toBe('review');
    });

    it('fails closed on an unknown cancellation response', async () => {
        bindings.CancelLogin.mockResolvedValueOnce(null);
        await expect(cancelLogin('local-attempt')).rejects.toThrow('Could not confirm');
    });
});
