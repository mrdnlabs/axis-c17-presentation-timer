// Renders video/explainer.html to an MP4: Chrome paints each frame through
// window.renderAt(t) and ffmpeg encodes the frames (H.264, 1920 x 1080).
//   node video/render.mjs                      -> video/out/c17-presenter-timer.mp4
//   node video/render.mjs --stills 3,9,20      -> PNG stills at those seconds (video/out/stills/)
//   options: --fps 30  --from 0 --to 65  --out out/name.mp4
import { spawn } from 'node:child_process';
import { mkdirSync, writeFileSync } from 'node:fs';
import { dirname } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { launch } from './cdp.mjs';

const args = process.argv.slice(2);
const opt = (name, def) => { const i = args.indexOf(`--${name}`); return i >= 0 ? args[i + 1] : def; };
const here = (p) => fileURLToPath(new URL(p, import.meta.url));
const fps = Number(opt('fps', 30));

const browser = await launch();
try {
  const page = await browser.newPage({ width: 1920, height: 1080, scale: 1 });
  await page.goto(pathToFileURL(here('./explainer.html')).href);
  const duration = await page.eval('window.ready.then(() => window.DURATION)');

  const stills = opt('stills');
  if (stills) {
    mkdirSync(here('./out/stills/'), { recursive: true });
    for (const t of stills.split(',').map(Number)) {
      await page.eval(`window.renderAt(${t})`);
      const file = here(`./out/stills/t${String(t).replace('.', '_')}.png`);
      writeFileSync(file, await page.shot('png'));
      console.log(`still ${t}s -> ${file}`);
    }
  } else {
    const from = Number(opt('from', 0)), to = Number(opt('to', duration));
    const out = here(opt('out', './out/c17-presenter-timer.mp4'));
    mkdirSync(dirname(out), { recursive: true });
    const frames = Math.round((to - from) * fps);
    const ff = spawn(process.env.FFMPEG || 'ffmpeg', [
      '-y', '-loglevel', 'error', '-f', 'image2pipe', '-framerate', String(fps), '-c:v', 'mjpeg', '-i', '-',
      '-c:v', 'libx264', '-preset', 'slow', '-crf', '18', '-pix_fmt', 'yuv420p', '-movflags', '+faststart', out,
    ], { stdio: ['pipe', 'inherit', 'inherit'] });
    const done = new Promise((res, rej) => ff.on('close', (c) => (c === 0 ? res() : rej(new Error(`ffmpeg exited with ${c}`)))));
    const t0 = Date.now();
    for (let i = 0; i < frames; i++) {
      await page.eval(`window.renderAt(${from + i / fps})`);
      const jpg = await page.shot('jpeg', 93);
      if (!ff.stdin.write(jpg)) await new Promise((r) => ff.stdin.once('drain', r));
      if (i % 300 === 0) console.log(`frame ${i}/${frames} (${((Date.now() - t0) / 1000).toFixed(0)} s)`);
    }
    ff.stdin.end();
    await done;
    console.log(`wrote ${out}: ${frames} frames at ${fps} fps in ${((Date.now() - t0) / 1000).toFixed(0)} s`);
  }
} finally {
  await browser.close();
}
