// Shared DOM helpers: icons, toasts, dialogs, live region, focus keeping and
// scaled canvases. The pages run under a strict CSP (no inline styles), so
// geometry is applied through the CSSOM (element.style.x = …), never markup.

import { esc } from './format.js';

export const $ = (s, r = document) => r.querySelector(s);
export const $$ = (s, r = document) => Array.from(r.querySelectorAll(s));

const ICONS = {
  check: '<path d="M5 12.5l4.5 4.5L19 7"/>',
  x: '<path d="M6 6l12 12M18 6L6 18"/>',
  lock: '<rect x="5" y="11" width="14" height="9" rx="2"/><path d="M8 11V8a4 4 0 0 1 8 0v3"/>',
  start: '<path d="M6 20V6h13"/>',
  end: '<path d="M5 18h13V4"/>',
  grip: '<path d="M4 6h16M4 12h16M4 18h16"/>',
  display: '<rect x="2.5" y="7" width="19" height="9" rx="1.5"/><path d="M8 20h8"/>',
  light: '<path d="M9 18h6M10 21h4M12 3a6 6 0 0 0-4 10.5V16h8v-2.5A6 6 0 0 0 12 3z"/>',
  sound: '<path d="M4 9h4l5-4v14l-5-4H4z"/><path d="M16.5 9a4 4 0 0 1 0 6"/>',
  mute: '<path d="M4 9h4l5-4v14l-5-4H4z"/><path d="M17 9.5l4 5M21 9.5l-4 5"/>',
  mic: '<rect x="9" y="3" width="6" height="11" rx="3"/><path d="M5.5 11a6.5 6.5 0 0 0 13 0M12 17.5V21"/>',
  micoff: '<rect x="9" y="3" width="6" height="11" rx="3"/><path d="M5.5 11a6.5 6.5 0 0 0 13 0M12 17.5V21M3 3l18 18"/>',
  link: '<path d="M4.5 12a10.5 10.5 0 0 1 15 0M8 15.5a5.5 5.5 0 0 1 8 0"/><circle cx="12" cy="19" r="1"/>',
  sync: '<path d="M20 12a8 8 0 1 1-2.4-5.7M20 4v5h-5"/>',
  warn: '<path d="M12 3.5l9.5 16.5h-19z"/><path d="M12 10v4.5M12 17.2v.3"/>',
  err: '<circle cx="12" cy="12" r="9"/><path d="M9 9l6 6M15 9l-6 6"/>',
  info: '<circle cx="12" cy="12" r="9"/><path d="M12 11v6M12 7.6v.4"/>',
  clock: '<circle cx="12" cy="12" r="9"/><path d="M12 7v5l3.5 2"/>',
  hold: '<path d="M8 12V5.5a1.5 1.5 0 0 1 3 0V11M11 10.5V4a1.5 1.5 0 0 1 3 0v6.5M14 10.5V5.5a1.5 1.5 0 0 1 3 0V13M17 10a1.5 1.5 0 0 1 3 0v4a7 7 0 0 1-7 7h-1a6.5 6.5 0 0 1-5.4-2.9L4 14.6a1.5 1.5 0 0 1 2.5-1.7L8 14.5"/>',
  next: '<path d="M5 5l10 7-10 7z"/><path d="M19 5v14"/>',
  play: '<path d="M7 5l12 7-12 7z"/>',
  undo: '<path d="M9 14L4 9l5-5"/><path d="M4 9h10.5a5.5 5.5 0 0 1 0 11H11"/>',
  upload: '<path d="M12 16V4M7 9l5-5 5 5M4 20h16"/>',
  download: '<path d="M12 4v12M7 11l5 5 5-5M4 20h16"/>',
  shield: '<path d="M12 3l8 3v6c0 4.9-3.4 8-8 9-4.6-1-8-4.1-8-9V6z"/>',
  power: '<path d="M12 3v8M6.3 7.3a8 8 0 1 0 11.4 0"/>',
  projector: '<rect x="2.5" y="8" width="19" height="9" rx="2"/><circle cx="15.5" cy="12.5" r="2.5"/><path d="M5.5 12.5h4"/>',
  shift: '<path d="M12 3v12M7 10l5 5 5-5M4 20h16"/>',
  phone: '<rect x="7" y="2.5" width="10" height="19" rx="2"/><path d="M11 18.5h2"/>',
  laptop: '<rect x="4" y="5" width="16" height="11" rx="1.5"/><path d="M2 19h20"/>',
  file: '<path d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8z"/><path d="M14 3v5h5"/>',
  dots: '<circle cx="6" cy="12" r="1.3"/><circle cx="12" cy="12" r="1.3"/><circle cx="18" cy="12" r="1.3"/>',
  plus: '<path d="M12 5v14M5 12h14"/>',
  trash: '<path d="M4 7h16M9 7V4h6v3M6 7l1 13h10l1-13"/>',
  edit: '<path d="M4 20h4L19 9l-4-4L4 16z"/><path d="M13.5 6.5l4 4"/>',
  gear: '<circle cx="12" cy="12" r="3"/><path d="M12 2.5v3M12 18.5v3M2.5 12h3M18.5 12h3M5.3 5.3l2.1 2.1M16.6 16.6l2.1 2.1M5.3 18.7l2.1-2.1M16.6 7.4l2.1-2.1"/>',
  expand: '<path d="M4 9V4h5M20 9V4h-5M4 15v5h5M20 15v5h-5"/>',
  user: '<circle cx="12" cy="8" r="4"/><path d="M4 21a8 8 0 0 1 16 0"/>',
  bot: '<rect x="5" y="8" width="14" height="11" rx="3"/><path d="M12 4v4M9 13h.01M15 13h.01"/>',
};

export function ic(name, cls) {
  return `<svg class="ic${cls ? ' ' + cls : ''}" viewBox="0 0 24 24" aria-hidden="true" focusable="false">${ICONS[name] || ''}</svg>`;
}

// --- live region ----------------------------------------------------------------

export function say(text) {
  const r = document.getElementById('sr');
  if (!r) return;
  r.textContent = '';
  setTimeout(() => { r.textContent = text; }, 30);
}

// --- toasts ---------------------------------------------------------------------

let toastSeq = 0;

// toast(msg, { kind: ''|'ok'|'bad'|'ask', actions: [{label, run}], ms, id, onExpire })
export function toast(msg, opt = {}) {
  const box = document.getElementById('toasts');
  if (!box) return null;
  const { kind = '', actions = [], ms = 6500, id, onExpire } = opt;
  const tid = id || 't' + (++toastSeq);
  removeToast(tid);
  const el = document.createElement('div');
  el.className = 'toast' + (kind ? ' ' + kind : '');
  el.dataset.tid = tid;
  const icon = kind === 'bad' ? 'err' : kind === 'ok' ? 'check' : kind === 'ask' ? 'undo' : 'info';
  el.innerHTML = `${ic(icon)}<span class="grow">${esc(msg)}</span>${actions.map((a, i) => `<button type="button" class="btn" data-tact="${i}">${esc(a.label)}</button>`).join('')}<button type="button" class="xbtn" data-tact="close" aria-label="Dismiss">${ic('x')}</button>`;
  el._actions = actions;
  el._onExpire = onExpire;
  box.appendChild(el);
  while (box.children.length > 3) box.firstElementChild.remove();
  el._timer = setTimeout(() => { if (el.isConnected) { el.remove(); if (el._onExpire) el._onExpire(); } }, ms);
  return el;
}

export function removeToast(id) {
  $$(`#toasts [data-tid="${CSS.escape(id)}"]`).forEach((x) => { clearTimeout(x._timer); x.remove(); });
}

export function bindToasts() {
  const box = document.getElementById('toasts');
  if (!box || box._bound) return;
  box._bound = true;
  box.addEventListener('click', (e) => {
    const b = e.target.closest('[data-tact]');
    if (!b) return;
    const t = b.closest('.toast');
    const act = b.dataset.tact;
    if (t) { clearTimeout(t._timer); t.remove(); }
    if (act === 'close') { if (t && t._onExpire) t._onExpire(); return; }
    const a = t && t._actions && t._actions[+act];
    if (a && a.run) a.run();
  });
}

// --- dialogs (one native <dialog id="dlg"> per page) ---------------------------

let DLG = null;

// openDialog(html, handlers, cls): buttons with data-dlg="name" call handlers[name];
// data-keep keeps the dialog open. Esc calls handlers.no.
export function openDialog(html, handlers = {}, cls = '') {
  const d = document.getElementById('dlg');
  d.className = cls;
  d.innerHTML = html;
  DLG = handlers;
  if (!d.open) d.showModal();
  const f = d.querySelector('[data-autofocus]') || d.querySelector('[data-dlg="no"]') || d.querySelector('button, input, select, textarea');
  if (f) f.focus();
  return d;
}

export function closeDialog() {
  const d = document.getElementById('dlg');
  DLG = null;
  if (d && d.open) d.close();
}

export function dialogOpen() {
  const d = document.getElementById('dlg');
  return !!(d && d.open);
}

export function bindDialog() {
  const d = document.getElementById('dlg');
  if (!d || d._bound) return;
  d._bound = true;
  d.addEventListener('click', (e) => {
    const b = e.target.closest('[data-dlg]');
    if (!b || b.disabled) return;
    const h = DLG && DLG[b.dataset.dlg];
    if (!('keep' in b.dataset)) closeDialog();
    if (h) h(b);
  });
  d.addEventListener('cancel', (e) => {
    const h = DLG && DLG.no;
    if (DLG && DLG.lock) { e.preventDefault(); return; }
    DLG = null;
    if (h) setTimeout(h);
  });
}

// ask(): a confirmation dialog that resolves true (yes) or false (no / Esc).
// The safe choice is focused.
export function ask({ title, icon = 'warn', body = '', yes = 'Continue', no = 'Cancel', danger = false, yesIcon = '' }) {
  return new Promise((resolve) => {
    openDialog(`<h2 class="dh" id="dlgTitle">${ic(icon)}${esc(title)}</h2><div class="db">${body}</div>
      <div class="df"><button type="button" class="btn" data-dlg="no">${esc(no)}</button>
      <button type="button" class="btn ${danger ? 'danger' : 'primary'}" data-dlg="yes">${yesIcon ? ic(yesIcon) : ''}${esc(yes)}</button></div>`,
    { yes: () => resolve(true), no: () => resolve(false) });
  });
}

// --- focus keeping across innerHTML re-renders (elements carry data-k keys) ----

export function keepFocus(fn) {
  const a = document.activeElement;
  const k = a && a.dataset ? a.dataset.k : null;
  const sel = a && typeof a.selectionStart === 'number' ? [a.selectionStart, a.selectionEnd] : null;
  fn();
  if (!k) return;
  const b = document.querySelector(`[data-k="${CSS.escape(k)}"]`);
  if (b && b !== document.activeElement) {
    b.focus({ preventScroll: true });
    if (sel && b.setSelectionRange) { try { b.setSelectionRange(sel[0], sel[1]); } catch { /* not a text input */ } }
  }
}

// setHTML only touches the DOM when the markup changed, and then patches it in
// place (morph) so buttons keep their identity: a click that straddles a
// re-render is not lost, and hover, focus and pointer capture survive.
export function setHTML(el, html) {
  if (!el) return false;
  if (el._html === html) return false;
  el._html = html;
  keepFocus(() => morph(el, html));
  return true;
}

// morph(el, html): minimal in-place DOM patch. Nodes are matched by position,
// tag and data-k. The style attribute is never touched (geometry and colours
// are set through the CSSOM; markup never carries inline styles), and the
// children of [data-live] elements belong to live painters (countdowns,
// mirrors) and are left alone.
export function morph(el, html) {
  const tpl = document.createElement('template');
  tpl.innerHTML = html;
  morphChildren(el, tpl.content);
}

function sameNode(a, b) {
  if (a.nodeType !== b.nodeType || a.nodeName !== b.nodeName) return false;
  if (a.nodeType !== 1) return true;
  return (a.getAttribute('data-k') || '') === (b.getAttribute('data-k') || '') && (a.id || '') === (b.id || '');
}

function morphChildren(from, to) {
  const a = Array.from(from.childNodes);
  const b = Array.from(to.childNodes);
  for (let i = 0; i < b.length; i++) {
    const nb = b[i];
    const na = a[i];
    if (!na) from.appendChild(nb);
    else if (sameNode(na, nb)) patchNode(na, nb);
    else from.replaceChild(nb, na);
  }
  for (let j = a.length - 1; j >= b.length; j--) if (a[j].parentNode === from) from.removeChild(a[j]);
}

function patchNode(x, y) {
  if (x.nodeType !== 1) { if (x.nodeValue !== y.nodeValue) x.nodeValue = y.nodeValue; return; }
  for (const at of Array.from(x.attributes)) if (at.name !== 'style' && !y.hasAttribute(at.name)) x.removeAttribute(at.name);
  for (const at of Array.from(y.attributes)) if (at.name !== 'style' && x.getAttribute(at.name) !== at.value) x.setAttribute(at.name, at.value);
  const tag = x.tagName;
  if (tag === 'INPUT') {
    if (x.type === 'checkbox' || x.type === 'radio') x.checked = y.hasAttribute('checked');
    else if (document.activeElement !== x && x.value !== (y.getAttribute('value') || '')) x.value = y.getAttribute('value') || '';
  }
  if (x.hasAttribute('data-live')) return;
  if (tag === 'TEXTAREA') { if (document.activeElement !== x && x.value !== y.value) x.value = y.value; return; }
  morphChildren(x, y);
  if (tag === 'SELECT') {
    const opt = Array.from(x.options).find((o) => o.hasAttribute('selected'));
    if (opt && x.value !== opt.value) x.value = opt.value;
  }
}

// --- geometry through the CSSOM -----------------------------------------------

// Elements rendered with data-gt (top px), data-gh (height px), data-gl (left %),
// data-gw (width %) get those values applied as styles.
export function applyGeom(root) {
  for (const el of root.querySelectorAll('[data-gt],[data-gh],[data-gl],[data-gw]')) {
    const d = el.dataset;
    if (d.gt !== undefined) el.style.top = d.gt + 'px';
    if (d.gh !== undefined) el.style.height = d.gh + 'px';
    if (d.gl !== undefined) el.style.left = d.gl + '%';
    if (d.gw !== undefined) el.style.width = d.gw + '%';
  }
}

// Scaled reference canvases (.scalebox > [data-base]) follow their box width.
const boxRO = typeof ResizeObserver !== 'undefined' ? new ResizeObserver((list) => { for (const en of list) fitBox(en.target); }) : null;

export function fitBox(box) {
  const c = box.firstElementChild;
  if (!c || !box.clientWidth) return;
  const s = box.clientWidth / (+c.dataset.base || 1920);
  c.style.transform = `scale(${s})`;
}

export function observeScale(root = document) {
  for (const b of root.querySelectorAll('.scalebox')) {
    if (!b._observed && boxRO) { b._observed = true; boxRO.observe(b); }
    fitBox(b);
  }
}

// Shrinks an element's font until its text fits its box width (C17 mirror text).
export function fitText(el, basePx, maxWidth, minPx = 60) {
  let fs = basePx;
  el.style.fontSize = fs + 'px';
  for (let i = 0; i < 12 && el.scrollWidth > maxWidth && fs > minPx; i++) {
    fs = Math.max(minPx, Math.floor(fs * 0.88));
    el.style.fontSize = fs + 'px';
  }
}
