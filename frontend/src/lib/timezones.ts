import fallback from './timezone-fallback.json';
import { timezoneOptions as options } from './timezone-catalog.js';
export { timezoneLabel, timezoneOffset } from './timezone-catalog.js';

export function timezoneOptions(current = '', date = new Date()) {
  return options(current, date, fallback);
}
