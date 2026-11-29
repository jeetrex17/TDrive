import { derived, get } from 'svelte/store';
import { isMobilePlatform } from '../../api/runtime';
import { appView } from '../app/app-store';
import { englishMessages } from './catalogs/en';
import catalogs from './catalogs/desktop';
import { workspaceEnglish } from './catalogs/workspace/en';
import { locale } from './locale-store';
import { translate, type Locale, type MessageKey } from './messages';
import { workspaceText, type WorkspaceKey } from './workspace-messages';

export type DesktopValues = Readonly<Record<string, string | number | null | undefined>>;
export type DesktopTranslator = (source: string, values?: DesktopValues) => string;

const desktopCatalogs: Partial<Record<Locale, Readonly<Record<string, string>>>> = catalogs;
const workspaceKeys = new Map(Object.entries(workspaceEnglish).map(([key, source]) => [source as string, key as WorkspaceKey]));
const settingsKeys = new Map(Object.entries(englishMessages).map(([key, source]) => [source as string, key as MessageKey]));

function interpolate(source: string, values?: DesktopValues): string {
    if (!values) return source;
    return source.replace(/\{([a-zA-Z][a-zA-Z0-9_]*)\}/g, (placeholder: string, key: string) => {
        const value = Object.prototype.hasOwnProperty.call(values, key) ? values[key] : undefined;
        return value === undefined || value === null ? placeholder : String(value);
    });
}

export const englishCopy: DesktopTranslator = interpolate;

export const desktopLocale = derived([locale, appView], ([$locale]): Locale => isMobilePlatform() ? 'en' : $locale);

export function desktopCopyFor(targetLocale: Locale): DesktopTranslator {
    const copy = desktopCatalogs[targetLocale];
    return (source, values) => {
        if (targetLocale === 'en') return interpolate(source, values);
        if (copy && Object.prototype.hasOwnProperty.call(copy, source)) {
            const translated = copy[source];
            // Product names are proper nouns, not translatable vocabulary. If a
            // catalog changes one, prefer the complete English source sentence
            // over shipping a misleading brand name to the user.
            if ((source.includes('TDrive') && !translated.includes('TDrive')) ||
                (source.includes('Telegram') && !translated.includes('Telegram'))) {
                return interpolate(source, values);
            }
            return interpolate(translated, values);
        }
        const workspaceKey = workspaceKeys.get(source);
        if (workspaceKey) return interpolate(workspaceText(workspaceKey, targetLocale), values);
        const settingsKey = settingsKeys.get(source);
        return interpolate(settingsKey ? translate(settingsKey, targetLocale) : source, values);
    };
}

export const desktopCopy = derived(desktopLocale, desktopCopyFor);

export function desktopText(source: string, values?: DesktopValues): string {
    return get(desktopCopy)(source, values);
}


export type DesktopPluralForms = Readonly<Partial<Record<Intl.LDMLPluralRule, string>> & { other: string }>;

/**
 * Selects the locale's CLDR plural category before translating a count message.
 * Callers provide locale-specific `one`, `few`, `many`, and `other` source keys
 * where the target language distinguishes those forms.
 */
export function desktopPluralFor(
    targetLocale: Locale,
    count: number,
    forms: DesktopPluralForms,
    values: DesktopValues = {},
): string {
    const category = new Intl.PluralRules(targetLocale).select(count);
    const source = forms[category] ?? forms.other;
    return desktopCopyFor(targetLocale)(source, { ...values, count });
}
