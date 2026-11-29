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

        let translated = source;
        if (copy && Object.prototype.hasOwnProperty.call(copy, source)) {
            translated = copy[source];
        } else {
            const workspaceKey = workspaceKeys.get(source);
            if (workspaceKey) translated = workspaceText(workspaceKey, targetLocale);
            else {
                const settingsKey = settingsKeys.get(source);
                if (settingsKey) translated = translate(settingsKey, targetLocale);
            }
        }

        // Product names are proper nouns, not translatable vocabulary. Apply
        // this guard after every catalog fallback, not only desktop strings.
        if ((source.includes('TDrive') && !translated.includes('TDrive')) ||
            (source.includes('Telegram') && !translated.includes('Telegram'))) {
            translated = source;
        }
        if (typeof values?.count === 'number') translated = applyCountPlural(source, translated, values.count, targetLocale);
        return interpolate(translated, values);
    };
}


type PluralNounRule = Readonly<{
    source: readonly string[];
    forms: Readonly<Partial<Record<Intl.LDMLPluralRule, string>>>;
    variants: readonly string[];
}>;

const countNouns: Partial<Record<'ru' | 'uk' | 'pl', readonly PluralNounRule[]>> = {
    ru: [
        { source: ['file', 'files'], forms: { one: 'файл', few: 'файла', many: 'файлов', other: 'файла' }, variants: ['файлов', 'файлы', 'файла', 'файл'] },
        { source: ['folder', 'folders'], forms: { one: 'папка', few: 'папки', many: 'папок', other: 'папки' }, variants: ['папок', 'папки', 'папка'] },
        { source: ['item', 'items'], forms: { one: 'элемент', few: 'элемента', many: 'элементов', other: 'элемента' }, variants: ['элементов', 'элементы', 'элемента', 'элемент', 'предметы', 'предмет'] },
        { source: ['archive', 'archives'], forms: { one: 'архив', few: 'архива', many: 'архивов', other: 'архива' }, variants: ['архивов', 'архивы', 'архива', 'архив'] },
        { source: ['page', 'pages'], forms: { one: 'страница', few: 'страницы', many: 'страниц', other: 'страницы' }, variants: ['страниц', 'страницы', 'страница'] },
        { source: ['error', 'errors'], forms: { one: 'ошибка', few: 'ошибки', many: 'ошибок', other: 'ошибки' }, variants: ['ошибок', 'ошибки', 'ошибка'] },
        { source: ['transfer', 'transfers'], forms: { one: 'передача', few: 'передачи', many: 'передач', other: 'передачи' }, variants: ['передач', 'передачи', 'передача'] },
        { source: ['upload', 'uploads'], forms: { one: 'загрузка', few: 'загрузки', many: 'загрузок', other: 'загрузки' }, variants: ['загрузок', 'загрузки', 'загрузка'] },
    ],
    uk: [
        { source: ['file', 'files'], forms: { one: 'файл', few: 'файли', many: 'файлів', other: 'файли' }, variants: ['файлів', 'файли', 'файл'] },
        { source: ['folder', 'folders'], forms: { one: 'папка', few: 'папки', many: 'папок', other: 'папки' }, variants: ['папок', 'папки', 'папка'] },
        { source: ['item', 'items'], forms: { one: 'елемент', few: 'елементи', many: 'елементів', other: 'елементи' }, variants: ['елементів', 'елементи', 'елемент'] },
        { source: ['archive', 'archives'], forms: { one: 'архів', few: 'архіви', many: 'архівів', other: 'архіви' }, variants: ['архівів', 'архіви', 'архів'] },
        { source: ['page', 'pages'], forms: { one: 'сторінка', few: 'сторінки', many: 'сторінок', other: 'сторінки' }, variants: ['сторінок', 'сторінки', 'сторінка'] },
        { source: ['error', 'errors'], forms: { one: 'помилка', few: 'помилки', many: 'помилок', other: 'помилки' }, variants: ['помилок', 'помилки', 'помилка'] },
        { source: ['transfer', 'transfers'], forms: { one: 'передача', few: 'передачі', many: 'передач', other: 'передачі' }, variants: ['передач', 'передачі', 'передача'] },
        { source: ['upload', 'uploads'], forms: { one: 'завантаження', few: 'завантаження', many: 'завантажень', other: 'завантаження' }, variants: ['завантажень', 'завантаження'] },
    ],
    pl: [
        { source: ['file', 'files'], forms: { one: 'plik', few: 'pliki', many: 'plików', other: 'pliku' }, variants: ['plików', 'pliki', 'plików', 'plik', 'pliku', 'Pliki', 'Plików'] },
        { source: ['folder', 'folders'], forms: { one: 'folder', few: 'foldery', many: 'folderów', other: 'folderu' }, variants: ['folderów', 'foldery', 'folder', 'Foldery'] },
        { source: ['item', 'items'], forms: { one: 'element', few: 'elementy', many: 'elementów', other: 'elementu' }, variants: ['elementów', 'elementy', 'element', 'Przedmioty', 'przedmioty'] },
        { source: ['archive', 'archives'], forms: { one: 'archiwum', few: 'archiwa', many: 'archiwów', other: 'archiwum' }, variants: ['archiwów', 'archiwa', 'Archiwum', 'archiwum'] },
        { source: ['page', 'pages'], forms: { one: 'strona', few: 'strony', many: 'stron', other: 'strony' }, variants: ['stron', 'strony', 'Strony', 'strona'] },
        { source: ['error', 'errors'], forms: { one: 'błąd', few: 'błędy', many: 'błędów', other: 'błędu' }, variants: ['błędów', 'błędy', 'Błędy', 'błąd'] },
        { source: ['transfer', 'transfers'], forms: { one: 'transfer', few: 'transfery', many: 'transferów', other: 'transferu' }, variants: ['transferów', 'transfery', 'transfer'] },
        { source: ['upload', 'uploads'], forms: { one: 'przesyłanie', few: 'przesyłania', many: 'przesyłań', other: 'przesyłania' }, variants: ['przesyłań', 'przesyłania', 'przesyłanie'] },
    ],
};

function applyCountPlural(source: string, translated: string, count: number, targetLocale: Locale): string {
    const sourceNoun = /\{count\}(?:\s+[a-z]+){0,2}\s+(files?|folders?|items?|archives?|pages?|errors?|transfers?|uploads?)\b/i.exec(source)?.[1]?.toLowerCase();
    if (!sourceNoun || !Number.isFinite(count)) return translated;
    const rule = countNouns[targetLocale as 'ru' | 'uk' | 'pl']?.find(({ source: nouns }) => nouns.includes(sourceNoun));
    if (!rule) return translated;
    const category = new Intl.PluralRules(targetLocale).select(count);
    const form = rule.forms[category] ?? rule.forms.other;
    if (!form) return translated;
    const lowered = translated.toLocaleLowerCase(targetLocale);
    for (const variant of rule.variants) {
        const index = lowered.indexOf(variant.toLocaleLowerCase(targetLocale));
        if (index >= 0) return translated.slice(0, index) + form + translated.slice(index + variant.length);
    }
    return translated;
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
