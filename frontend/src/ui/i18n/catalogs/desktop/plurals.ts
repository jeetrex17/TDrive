export type CountForms = Readonly<Partial<Record<Intl.LDMLPluralRule, string>> & { other: string }>;

/** Russian and Ukrainian usually use their few-form case after a fraction. */
export function countForms(one: string, few: string, many: string, other = few): CountForms {
    return { one, few, many, other };
}
