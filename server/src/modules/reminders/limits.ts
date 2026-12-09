import { getConfig } from '../../config/index.js';

export const REMINDER_LIMITS = {
  get pending() {
    return getConfig().limits.reminders.pending;
  },
  get total() {
    return getConfig().limits.reminders.total;
  },
};
