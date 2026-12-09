// Captures the app's pages from the local dev server (simulator, demo agenda)
// for the explainer video, plus where the key controls sit on each page so the
// video's callouts can point at them.  Usage: node video/capture.mjs
import { mkdirSync, writeFileSync } from 'node:fs';
import { setTimeout as sleep } from 'node:timers/promises';
import { launch } from './cdp.mjs';

const base = process.env.APP_URL || 'http://127.0.0.1:8017/local/c17timer';
const out = new URL('./assets/', import.meta.url);
mkdirSync(out, { recursive: true });

const shots = [
  { name: 'moderator-desktop', path: '/op/', width: 1600, height: 900, scale: 1.2 },
  { name: 'moderator-phone', path: '/op/', width: 390, height: 844, scale: 2, mobile: true },
  { name: 'projector', path: '/view/', width: 1920, height: 1080, scale: 1 },
];

// Rectangles (CSS px of the page) of visible controls, found by their text or role.
const locate = `(() => {
  const vis = (el) => { const r = el.getBoundingClientRect(); return r.width > 4 && r.height > 4 && r.bottom > 0 && r.top < innerHeight; };
  const rect = (el) => { if (!el) return null; const r = el.getBoundingClientRect(); return { x: r.x, y: r.y, w: r.width, h: r.height }; };
  const byText = (re) => [...document.querySelectorAll('button, a, [role=button]')].find((b) => vis(b) && re.test(b.textContent.trim()));
  const first = (sel) => [...document.querySelectorAll(sel)].find(vis);
  return {
    hold: rect(byText(/^(hold|release)\\b/i)),
    next: rect(byText(/^next\\b/i)),
    undo: rect(byText(/^undo\\b/i)),
    mirror: rect(first('[data-c17]')),
    timeline: rect(first('[class*=timeline], [class*=lane], [class*=track]')),
    viewport: { w: innerWidth, h: innerHeight },
  };
})()`;

const browser = await launch();
try {
  const layout = {};
  for (const s of shots) {
    const page = await browser.newPage(s);
    await page.goto(base + s.path);
    await sleep(4000); // first snapshot over SSE, fonts, first paint
    layout[s.name] = { ...(await page.eval(locate)), scale: s.scale };
    writeFileSync(new URL(`${s.name}.png`, out), await page.shot('png'));
    await page.send('Page.close').catch(() => {});
    page.close();
    console.log(`captured ${s.name}`, JSON.stringify(layout[s.name]));
  }
  writeFileSync(new URL('layout.json', out), JSON.stringify(layout, null, 2));
} finally {
  await browser.close();
}
