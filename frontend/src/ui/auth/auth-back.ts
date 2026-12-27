import { hasActiveModal } from '../modals/modal-a11y';
import { pushSheet } from '../modals/sheet-stack';

// The hardware Back gesture and Escape must follow the visible action.
// A later modal stacks above this page and handles Escape first.
export function installAuthBack(mobile: boolean, back: () => void): () => void {
    const onEscape = (event: KeyboardEvent) => {
        if (event.key !== 'Escape' || event.defaultPrevented || event.isComposing || event.repeat || hasActiveModal()) return;
        event.preventDefault();
        back();
    };
    window.addEventListener('keydown', onEscape);
    const sheet = mobile ? pushSheet(back) : null;
    return () => {
        window.removeEventListener('keydown', onEscape);
        sheet?.release();
    };
}
