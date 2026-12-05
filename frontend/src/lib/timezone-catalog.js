// Shared by the admin SPA and the server-rendered booking/manage pages.
// IANA identifiers are stored; friendly names and offsets are presentation only.
// Keep exports as top-level declarations: frontend/timezones.go wraps this module
// for the framework-free public pages without maintaining a second catalog.
const common = {
  UTC: ['UTC', 'UTC', 'GMT Coordinated Universal Time'],
  'Pacific/Honolulu': ['Americas', 'Hawaii — Honolulu', 'HST'],
  'America/Anchorage': ['Americas', 'Alaska — Anchorage', 'AKST AKDT'],
  'America/Los_Angeles': ['Americas', 'Pacific — Los Angeles', 'PST PDT California Seattle Vancouver'],
  'America/Phoenix': ['Americas', 'Arizona — Phoenix', 'MST no daylight saving'],
  'America/Denver': ['Americas', 'Mountain — Denver', 'MST MDT Colorado'],
  'America/Chicago': ['Americas', 'Central — Chicago', 'CST CDT Texas Dallas'],
  'America/New_York': ['Americas', 'Eastern — New York', 'EST EDT Toronto Florida'],
  'America/Halifax': ['Americas', 'Atlantic — Halifax', 'AST ADT Canada'],
  'America/St_Johns': ['Americas', 'Newfoundland — St. John’s', 'NST NDT Canada'],
  'America/Mexico_City': ['Americas', 'Mexico — Mexico City', ''],
  'America/Bogota': ['Americas', 'Colombia — Bogotá', ''],
  'America/Lima': ['Americas', 'Peru — Lima', ''],
  'America/Sao_Paulo': ['Americas', 'Brazil — São Paulo', ''],
  'America/Argentina/Buenos_Aires': ['Americas', 'Argentina — Buenos Aires', ''],
  'America/Santiago': ['Americas', 'Chile — Santiago', ''],
  'Europe/London': ['Europe', 'United Kingdom — London', 'GMT BST Britain England'],
  'Europe/Dublin': ['Europe', 'Ireland — Dublin', 'GMT IST'],
  'Europe/Lisbon': ['Europe', 'Portugal — Lisbon', 'WET WEST'],
  'Europe/Paris': ['Europe', 'France — Paris', 'CET CEST'],
  'Europe/Berlin': ['Europe', 'Germany — Berlin', 'CET CEST'],
  'Europe/Amsterdam': ['Europe', 'Netherlands — Amsterdam', 'CET CEST'],
  'Europe/Madrid': ['Europe', 'Spain — Madrid', 'CET CEST'],
  'Europe/Rome': ['Europe', 'Italy — Rome', 'CET CEST'],
  'Europe/Warsaw': ['Europe', 'Poland — Warsaw', 'CET CEST'],
  'Europe/Athens': ['Europe', 'Greece — Athens', 'EET EEST'],
  'Europe/Helsinki': ['Europe', 'Finland — Helsinki', 'EET EEST'],
  'Europe/Istanbul': ['Europe', 'Türkiye — Istanbul', 'Turkey'],
  'Europe/Moscow': ['Europe', 'Russia — Moscow', 'MSK'],
  'Africa/Casablanca': ['Africa', 'Morocco — Casablanca', ''],
  'Africa/Lagos': ['Africa', 'Nigeria — Lagos', 'WAT'],
  'Africa/Johannesburg': ['Africa', 'South Africa — Johannesburg', 'SAST'],
  'Africa/Cairo': ['Africa', 'Egypt — Cairo', 'EET EEST'],
  'Africa/Nairobi': ['Africa', 'Kenya — Nairobi', 'EAT'],
  'Asia/Jerusalem': ['Asia', 'Israel — Jerusalem', 'IST IDT'],
  'Asia/Riyadh': ['Asia', 'Saudi Arabia — Riyadh', ''],
  'Asia/Dubai': ['Asia', 'United Arab Emirates — Dubai', 'UAE GST'],
  'Asia/Tehran': ['Asia', 'Iran — Tehran', ''],
  'Asia/Karachi': ['Asia', 'Pakistan — Karachi', 'PKT'],
  'Asia/Kolkata': ['Asia', 'India — Kolkata', 'IST Calcutta Mumbai Delhi'],
  'Asia/Kathmandu': ['Asia', 'Nepal — Kathmandu', 'NPT Katmandu'],
  'Asia/Dhaka': ['Asia', 'Bangladesh — Dhaka', ''],
  'Asia/Yangon': ['Asia', 'Myanmar — Yangon', 'Rangoon'],
  'Asia/Bangkok': ['Asia', 'Thailand — Bangkok', 'ICT'],
  'Asia/Jakarta': ['Asia', 'Indonesia — Jakarta', 'WIB'],
  'Asia/Singapore': ['Asia', 'Singapore', 'SGT'],
  'Asia/Hong_Kong': ['Asia', 'Hong Kong', 'HKT'],
  'Asia/Shanghai': ['Asia', 'China — Shanghai', 'CST Beijing'],
  'Asia/Taipei': ['Asia', 'Taiwan — Taipei', ''],
  'Asia/Tokyo': ['Asia', 'Japan — Tokyo', 'JST'],
  'Asia/Seoul': ['Asia', 'South Korea — Seoul', 'KST'],
  'Australia/Perth': ['Oceania', 'Western Australia — Perth', 'AWST'],
  'Australia/Darwin': ['Oceania', 'Northern Territory — Darwin', 'ACST'],
  'Australia/Adelaide': ['Oceania', 'South Australia — Adelaide', 'ACST ACDT'],
  'Australia/Brisbane': ['Oceania', 'Queensland — Brisbane', 'AEST'],
  'Australia/Sydney': ['Oceania', 'New South Wales — Sydney', 'AEST AEDT Australia'],
  'Australia/Melbourne': ['Oceania', 'Victoria — Melbourne', 'AEST AEDT Australia'],
  'Pacific/Auckland': ['Oceania', 'New Zealand — Auckland', 'NZST NZDT'],
  'Pacific/Fiji': ['Oceania', 'Fiji', ''],
  'Pacific/Guam': ['Oceania', 'Guam', 'ChST']
};

const groups = ['UTC', 'Americas', 'Europe', 'Africa', 'Asia', 'Oceania', 'Other'];
const canonical = { 'Asia/Calcutta': 'Asia/Kolkata', 'Asia/Katmandu': 'Asia/Kathmandu', 'Asia/Rangoon': 'Asia/Yangon', 'America/Buenos_Aires': 'America/Argentina/Buenos_Aires' };

/** @param {string} zone @param {Date} [date] */
export function timezoneOffset(zone, date = new Date()) {
  try {
    const text = new Intl.DateTimeFormat('en-US', { timeZone: zone, timeZoneName: 'shortOffset' })
      .formatToParts(date).find(p => p.type === 'timeZoneName')?.value || 'GMT';
    const match = text.match(/GMT([+-])(\d{1,2})(?::(\d{2}))?/);
    if (!match) return { label: 'UTC+00:00', minutes: 0 };
    return { label: `UTC${match[1]}${match[2].padStart(2, '0')}:${match[3] || '00'}`,
      minutes: (match[1] === '-' ? -1 : 1) * (+match[2] * 60 + +(match[3] || 0)) };
  } catch { return { label: '', minutes: 0 }; }
}

/** @param {string} zone @param {Date} [date] */
export function timezoneLabel(zone, date = new Date()) {
  const key = canonical[/** @type {keyof typeof canonical} */ (zone)] || zone;
  const entry = common[/** @type {keyof typeof common} */ (key)];
  const name = entry?.[1] || zone.replaceAll('_', ' ').split('/').slice(1).join(' / ') || zone;
  const offset = timezoneOffset(zone, date).label;
  let abbreviation = '';
  try {
    const short = new Intl.DateTimeFormat(zone === 'Europe/London' ? 'en-GB' : 'en-US', { timeZone: zone, timeZoneName: 'short' })
      .formatToParts(date).find(p => p.type === 'timeZoneName')?.value || '';
    if (!/^GMT[+-]|^UTC$/.test(short)) abbreviation = short;
  } catch { /* Preserve saved IDs unsupported by the browser's ICU. */ }
  return `${name}${offset ? ` (${abbreviation ? abbreviation + ', ' : ''}${offset})` : ''}`;
}

/**
 * The common list is only a presentation filter. Search always includes the full
 * runtime catalog plus saved IDs and fallback names; no stored zone is rewritten.
 * @param {string} [current] @param {Date} [date] @param {string[]} [fallback]
 */
export function timezoneOptions(current = '', date = new Date(), fallback = []) {
  let zones = fallback;
  try { if (typeof Intl.supportedValuesOf === 'function') zones = Intl.supportedValuesOf('timeZone'); } catch { /* Older ICU. */ }
  const names = [...new Set([...zones, ...fallback, ...Object.keys(common), current].filter(Boolean))];
  return names.filter(value => !canonical[/** @type {keyof typeof canonical} */ (value)] || value === current).map(value => {
    const entry = common[/** @type {keyof typeof common} */ (canonical[/** @type {keyof typeof canonical} */ (value)] || value)];
    const region = value.split('/')[0];
    const group = entry?.[0] || ({ America: 'Americas', Atlantic: 'Americas', Europe: 'Europe', Africa: 'Africa', Asia: 'Asia', Australia: 'Oceania', Pacific: 'Oceania' })[region] || 'Other';
    const offset = timezoneOffset(value, date);
    return { value, label: timezoneLabel(value, date), group, common: !!entry || value === current,
      keywords: `${entry?.[2] || ''} ${value.replaceAll('_', ' ')} ${offset.label} ${offset.label.replace('UTC', 'GMT').replace(/([+-])0(\d)/, '$1$2')}`,
      offset: offset.minutes };
  }).sort((a,b) => groups.indexOf(a.group) - groups.indexOf(b.group) || a.offset - b.offset || a.label.localeCompare(b.label));
}
