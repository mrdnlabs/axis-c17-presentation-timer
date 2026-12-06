// C17 mirror: "what the presenter sees", drawn from the device output state the
// server publishes (output.shown = last frame the C17 accepted, output.light =
// LED level). Reference canvas 1920 x 480, scaled to its box.

import { fitText } from './ui.js';

const SIZE_PX = { large: 380, medium: 250, small: 170 };
const LED = { normal: 'green', warning: 'amber', final: 'amber', time: 'red' };

export function c17Html(size, key) {
  return `<div class="dev${size === 'sm' ? ' sm' : ''}" data-c17="${key}" aria-hidden="true"><div class="scalebox lcdbox"><div class="lcd" data-base="1920"><span class="lcdt" data-live></span></div></div><div class="led"></div></div>`;
}

// view: { text, fg, bg, size, led: 'green'|'amber'|'red'|'', rehearse: bool }
export function paintC17(root, view) {
  if (!root) return;
  const lcd = root.querySelector('.lcd');
  const t = root.querySelector('.lcdt');
  const led = root.querySelector('.led');
  const cls = 'lcd' + (view.rehearse ? ' rehearse' : '') + (view.text ? '' : ' blank');
  if (lcd.className !== cls) lcd.className = cls;
  if (lcd.style.backgroundColor !== cssColor(view.bg)) lcd.style.backgroundColor = view.bg || '#000000';
  if (t.style.color !== cssColor(view.fg)) t.style.color = view.fg || '#ffffff';
  const sig = `${view.text}|${view.size}`;
  if (t._sig !== sig) {
    t._sig = sig;
    t.textContent = view.text || '';
    fitText(t, SIZE_PX[view.size] || SIZE_PX.large, 1840);
  }
  const lc = 'led' + (view.led ? ' ' + view.led : '');
  if (led.className !== lc) led.className = lc;
}

function cssColor(hex) {
  const m = /^#([0-9a-f]{2})([0-9a-f]{2})([0-9a-f]{2})$/i.exec(hex || '');
  return m ? `rgb(${parseInt(m[1], 16)}, ${parseInt(m[2], 16)}, ${parseInt(m[3], 16)})` : '';
}

// viewFromOutput turns an OutputState into a mirror view. The last frame the
// device accepted wins; without one the display is clear.
export function viewFromOutput(out) {
  if (!out) return { text: '', led: '' };
  const f = out.shown;
  const view = { text: '', led: LED[out.light] || '' };
  if (f && f.display_on !== false && f.text) {
    view.text = f.text;
    view.fg = f.text_color;
    view.bg = f.background_color;
    view.size = f.text_size || 'large';
  }
  return view;
}

// A rehearsal preview (disarmed): the countdown the presenter would see, drawn
// with a dashed frame and never sent to the device.
export function rehearsalView(text, level, colors) {
  const c = (colors && colors[level]) || null;
  return { text, fg: c ? c.text : '#FFFFFF', bg: c ? c.background : '#000000', size: 'large', led: '', rehearse: true };
}
