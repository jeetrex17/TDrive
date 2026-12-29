// Splits pasted text into the links to import: one per line or separated by
// spaces, duplicates dropped, order kept. Whether a link is usable is decided
// by the backend, which reports each one it could not download.
export function parseLinkList(text: string): string[] {
    const seen = new Set<string>();
    const links: string[] = [];
    for (const token of text.split(/\s+/)) {
        const link = token.trim();
        if (!link || seen.has(link)) continue;
        seen.add(link);
        links.push(link);
    }
    return links;
}
