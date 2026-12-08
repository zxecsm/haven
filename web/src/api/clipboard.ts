import { get, post } from './http';

export interface ClipboardContent {
  text: string;
  source: string;
  updatedAt: number;
}

export const clipboardApi = {
  get(): Promise<ClipboardContent> {
    return get<ClipboardContent>('/clipboard');
  },

  send(input: { text: string; source?: string; clientConnId?: string }): Promise<ClipboardContent> {
    return post<ClipboardContent>('/clipboard', input);
  },
};
