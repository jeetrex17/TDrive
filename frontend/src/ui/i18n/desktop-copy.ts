import { derived, get } from 'svelte/store';
import { isMobilePlatform } from '../../api/runtime';
import { appView } from '../app/app-store';
import { englishMessages } from './catalogs/en';
import catalogs from './catalogs/desktop';
import { errorTranslation } from './catalogs/desktop/error-copy';
import { workspaceEnglish } from './catalogs/workspace/en';
import { desktopCountTemplate } from './desktop-count-copy';
import { locale } from './locale-store';
import { translate, type Locale, type MessageKey } from './messages';
import { workspaceText, type WorkspaceKey } from './workspace-messages';

export type DesktopValues = Readonly<Record<string, string | number | null | undefined>>;
interface CopyOptions {
    formatCount?: boolean;
}
export type DesktopTranslator = (source: string, values?: DesktopValues, options?: CopyOptions) => string;

const desktopCatalogs: Partial<Record<Locale, Readonly<Record<string, string>>>> = catalogs;
const workspaceKeys = new Map(Object.entries(workspaceEnglish).map(([key, source]) => [source as string, key as WorkspaceKey]));
const settingsKeys = new Map(Object.entries(englishMessages).map(([key, source]) => [source as string, key as MessageKey]));

function interpolate(source: string, values?: DesktopValues, options?: CopyOptions, targetLocale?: Locale): string {
    if (!values) return source;
    return source.replace(/\{([a-zA-Z][a-zA-Z0-9_]*)\}/g, (placeholder: string, key: string) => {
        const value = Object.prototype.hasOwnProperty.call(values, key) ? values[key] : undefined;
        if (key === 'count' && options?.formatCount && typeof value === 'number') return value.toLocaleString(targetLocale);
        return value === undefined || value === null ? placeholder : String(value);
    });
}

export const englishCopy: DesktopTranslator = interpolate;

export const desktopLocale = derived([locale, appView], ([$locale]): Locale => isMobilePlatform() ? 'en' : $locale);

export function desktopCopyFor(targetLocale: Locale): DesktopTranslator {
    const copy = desktopCatalogs[targetLocale];
    return (source, values, options) => {
        if (targetLocale === 'en') return interpolate(source, values, options, targetLocale);

        let translated = source;
        if (copy && Object.prototype.hasOwnProperty.call(copy, source)) {
            translated = copy[source];
        } else {
            const errorCopy = errorTranslation(targetLocale, source);
            const workspaceKey = workspaceKeys.get(source);
            if (errorCopy !== undefined) translated = errorCopy;
            else if (workspaceKey) translated = workspaceText(workspaceKey, targetLocale);
            else {
                const settingsKey = settingsKeys.get(source);
                if (settingsKey) translated = translate(settingsKey, targetLocale);
            }
        }

        const countTemplate = desktopCountTemplate(targetLocale, source, values?.count);
        return interpolate(countTemplate ?? translated, values, options, targetLocale);
    };
}

export const desktopCopy = derived(desktopLocale, desktopCopyFor);

export function desktopText(source: string, values?: DesktopValues): string {
    return get(desktopCopy)(source, values);
}
