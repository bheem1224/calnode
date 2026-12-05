// Public book/manage timezone control. Catalog and offsets come from the same
// module as the admin SPA; callbacks retain each page's availability behavior.
globalThis.mountTimezonePicker = function ({ getZone, getDate, onChange }) {
  const el = id => document.getElementById(id);
  const trigger = el('tz-btn'), popover = el('tz-popover'), search = el('tz-search'), list = el('tz-list');
  if (!trigger || !popover || !search || !list) return { refresh() {} };
  const select = el('tz-select');
  let showAll = false;
  let options = [];
  function close() { popover.hidden = true; trigger.setAttribute('aria-expanded', 'false'); }
  function refresh() {
    const zone = getZone(), date = getDate();
    el('tz-btn-label').textContent = CalnodeTimezones.timezoneLabel(zone, date);
    // Retain the hidden select for preview/embedding integrations.
    if (select) { select.replaceChildren(new Option(zone, zone, true, true)); }
  }
  function render() {
    const query = search.value.trim().toLowerCase().replaceAll('_', ' ');
    const matches = options.filter(item => query
      ? `${item.label} ${item.value.replaceAll('_', ' ')} ${item.keywords}`.toLowerCase().includes(query)
      : showAll || item.common);
    list.replaceChildren();
    let group = '';
    for (const item of matches) {
      if (item.group !== group) {
        group = item.group;
        const heading = document.createElement('li'); heading.className = 'tz-group'; heading.textContent = group;
        list.append(heading);
      }
      const row = document.createElement('li'), button = document.createElement('button');
      button.type = 'button'; button.className = 'tz-opt' + (item.value === getZone() ? ' active' : '');
      button.textContent = item.label;
      button.addEventListener('click', async () => { close(); trigger.focus(); await onChange(item.value); refresh(); });
      row.append(button); list.append(row);
    }
    if (!matches.length) { const row = document.createElement('li'); row.className = 'tz-empty'; row.textContent = 'No matching timezones'; list.append(row); }
    if (!query && !showAll) {
      const row = document.createElement('li'), button = document.createElement('button');
      button.type = 'button'; button.className = 'tz-opt'; button.textContent = 'All timezones';
      button.addEventListener('click', () => { showAll = true; render(); search.focus({preventScroll:true}); });
      row.append(button); list.append(row);
    }
  }
  trigger.addEventListener('click', () => {
    const opening = popover.hidden;
    close(); if (!opening) return;
    options = CalnodeTimezones.timezoneOptions(getZone(), getDate());
    showAll = false; search.value = ''; render(); popover.hidden = false;
    // Keep the list inside the viewport, including short mobile calendar panels.
    const anchor = trigger.getBoundingClientRect();
    popover.style.position = 'fixed'; popover.style.bottom = 'auto'; popover.style.marginBottom = '0';
    popover.style.width = Math.min(300, innerWidth - 32) + 'px';
    popover.style.left = Math.max(16, Math.min(anchor.left, innerWidth - popover.offsetWidth - 16)) + 'px';
    const height = popover.offsetHeight;
    popover.style.top = Math.max(8, Math.min(anchor.top > height + 8 ? anchor.top - height - 6 : anchor.bottom + 6, innerHeight - height - 8)) + 'px';
    trigger.setAttribute('aria-expanded', 'true'); search.focus({preventScroll:true});
  });
  search.addEventListener('input', render);
  document.addEventListener('click', event => { if (!popover.contains(event.target) && !trigger.contains(event.target)) close(); });
  window.addEventListener('resize', close);
  trigger.closest('.tz-label').addEventListener('keydown', event => {
    if (event.key === 'Escape') { event.preventDefault(); close(); trigger.focus(); }
    if (event.key === 'ArrowDown' && event.target === search) { event.preventDefault(); list.querySelector('button')?.focus(); }
  });
  refresh();
  return { refresh };
};
