import { get, post } from './http';
import type { components } from './generated/schema';

export type ClipboardContent = components['schemas']['ClipboardContent'];

export const clipboardApi = {
  get(): Promise<ClipboardContent> {
    return get<ClipboardContent>('/clipboard');
  },

  send(input: { text: string; source?: string; clientConnId?: string }): Promise<ClipboardContent> {
    return post<ClipboardContent>('/clipboard', input);
  },
};
