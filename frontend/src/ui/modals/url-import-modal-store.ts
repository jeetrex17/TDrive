import { createModalController } from './modal-store';
import type { URLImportReviewItem } from '../../modules/url-import-model';

export interface ImportDestinationEntry {
    id: string;
    name: string;
}

/**
 * Present when Settings asks for a destination: the review then offers a
 * folder picker inside the open drive. `path` runs from the drive root to
 * `parentID`; an empty path is the drive root.
 */
export interface ImportDestinationChoice {
    driveTitle: string;
    parentID: string;
    path: ImportDestinationEntry[];
}

export interface URLImportPayload {
    destination: string;
    personal: boolean;
    preflightID: string;
    expectedChannelID: number;
    items?: URLImportReviewItem[];
    destinationChoice?: ImportDestinationChoice;
    /** Folder the rows go to when no picker is offered; used to spot duplicates. */
    parentID?: string;
    /** This batch's Encrypt checkbox; starts at the Settings default for the drive. */
    encrypt?: boolean;
}

/** Where the review currently imports to. */
export function importDestinationParent(payload: URLImportPayload): string | undefined {
    return payload.destinationChoice ? payload.destinationChoice.parentID : payload.parentID;
}

/** The "Drive / folder / sub-folder" label shown and recorded for a destination. */
export function importDestinationLabel(choice: ImportDestinationChoice): string {
    const folders = choice.path.map((entry) => entry.name).filter(Boolean).join(' / ');
    return folders ? `${choice.driveTitle} / ${folders}` : choice.driveTitle;
}

export const urlImportModal = createModalController<URLImportPayload>();
