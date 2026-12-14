import { writable } from 'svelte/store';
import type { CopyOperation } from '../api/source-copies';

/**
 * Copy to operations shared by Activity, the mobile Transfers tab and its
 * badge. It lives apart from source-copies.ts so the mobile shell store can
 * read it without importing the copy flow and its drive dependencies.
 */
export const copyOperations = writable<readonly CopyOperation[]>([]);
