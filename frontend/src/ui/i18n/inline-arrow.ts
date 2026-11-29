/** Left and right move in opposite inline directions in an RTL layout. */
export function inlineArrowStep(key: string, container: Element): -1 | 0 | 1 {
    if (key !== 'ArrowLeft' && key !== 'ArrowRight') return 0;
    const forward = getComputedStyle(container).direction === 'rtl' ? 'ArrowLeft' : 'ArrowRight';
    return key === forward ? 1 : -1;
}
