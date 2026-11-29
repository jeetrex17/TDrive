import { polishCounts } from './catalogs/desktop/plurals-pl';
import { russianCounts } from './catalogs/desktop/plurals-ru';
import { ukrainianCounts } from './catalogs/desktop/plurals-uk';
import type { CountForms } from './catalogs/desktop/plurals';
import type { Locale } from './messages';

type CountLocale = Extract<Locale, 'ru' | 'uk' | 'pl'>;
type CountMessage = keyof typeof russianCounts;

const catalogs: Readonly<Record<CountLocale, Readonly<Record<CountMessage, CountForms>>>> = {
    ru: russianCounts,
    uk: ukrainianCounts,
    pl: polishCounts,
};
const rules = { ru: new Intl.PluralRules('ru'), uk: new Intl.PluralRules('uk'), pl: new Intl.PluralRules('pl') };

// Callers choose English singular/plural keys before selecting a locale. In
// these locales either English key uses the same set of complete messages.
const aliases = new Map<string, CountMessage>([
    ['{count} file', '{count} files'],
    ["{count} file didn't upload", "{count} files didn't upload"],
    ['{count} more file will appear here as the upload reaches them.', '{count} more files will appear here as the upload reaches them.'],
    ['Notifications, {count} error', 'Notifications, {count} errors'],
    ['Notifications, {count} transfer in progress', 'Notifications, {count} transfers in progress'],
    ['Notifications, {count} transfer in progress or waiting', 'Notifications, {count} transfers in progress or waiting'],
    ['Queued · {count} upload ahead', 'Queued · {count} uploads ahead'],
]);

export function desktopCountTemplate(locale: Locale, source: string, value: string | number | null | undefined): string | undefined {
    if (locale !== 'ru' && locale !== 'uk' && locale !== 'pl') return;
    const messages: Readonly<Record<string, CountForms>> = catalogs[locale];
    const key = aliases.get(source) ?? source;
    if (!Object.prototype.hasOwnProperty.call(messages, key)) return;
    // Version-one Activity notices stored counts as literal ASCII digits.
    // Keep those digits for interpolation and use their value for grammar.
    const count = typeof value === 'string' && /^(?:0|[1-9][0-9]{0,14})$/.test(value) ? Number(value) : value;
    if (typeof count !== 'number' || !Number.isFinite(count)) return;
    const forms = messages[key];
    return forms[rules[locale].select(count)] ?? forms.other;
}
