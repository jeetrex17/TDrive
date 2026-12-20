import { createModalController } from './modal-store';

export interface LinkDownloadProgressView {
    position: number;
    count: number;
    name: string;
    received: number;
    size: number;
}

export interface LinkImportPayload {
    progress: LinkDownloadProgressView | null;
}

export const linkImportModal = createModalController<LinkImportPayload>();
