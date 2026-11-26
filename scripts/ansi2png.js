// Renders an ANSI capture (e.g. from `tmux capture-pane -e -p`) to a PNG that
// looks like a terminal window. Used to produce README screenshots.
//
//   node scripts/ansi2png.js capture.ansi out.png [title]
const fs = require('fs');
const { chromium } = require('playwright');

const [, , input, output, title = 'dbex'] = process.argv;
const raw = fs.readFileSync(input, 'utf8').replace(/\n+$/, '');

const base16 = ['#1e2030', '#ed8796', '#a6da95', '#eed49f', '#8aadf4', '#f5bde6', '#8bd5ca', '#b8c0e0',
  '#5b6078', '#ed8796', '#a6da95', '#eed49f', '#8aadf4', '#f5bde6', '#8bd5ca', '#a5adcb'];
function c256(n) {
  if (n < 16) return base16[n];
  if (n < 232) {
    n -= 16;
    const v = [0, 95, 135, 175, 215, 255];
    return `rgb(${v[Math.floor(n / 36)]},${v[Math.floor(n / 6) % 6]},${v[n % 6]})`;
  }
  const g = 8 + (n - 232) * 10;
  return `rgb(${g},${g},${g})`;
}

const esc = (s) => s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');

function convert(text) {
  let st = {};
  let out = '';
  let buf = '';
  const flush = () => {
    if (!buf) return;
    let fg = st.fg, bg = st.bg;
    if (st.inv) [fg, bg] = [bg || '#24273a', fg || '#cad3f5'];
    const css = [];
    if (fg) css.push(`color:${fg}`);
    if (bg) css.push(`background:${bg}`);
    if (st.bold) css.push('font-weight:700');
    if (st.ital) css.push('font-style:italic');
    if (st.ul) css.push('text-decoration:underline');
    if (st.faint) css.push('opacity:.6');
    out += css.length ? `<span style="${css.join(';')}">${esc(buf)}</span>` : esc(buf);
    buf = '';
  };
  const re = /\x1b\[([0-9;:]*)m|\x1b\][^\x07]*\x07|\x1b\[[0-9;?]*[A-Za-ln-z]/g;
  let last = 0, m;
  while ((m = re.exec(text))) {
    buf += text.slice(last, m.index);
    last = re.lastIndex;
    if (m[1] === undefined) continue;
    flush();
    const p = m[1] === '' ? [0] : m[1].split(/[;:]/).map(Number);
    for (let i = 0; i < p.length; i++) {
      const n = p[i];
      if (n === 0) st = {};
      else if (n === 1) st.bold = true;
      else if (n === 2) st.faint = true;
      else if (n === 3) st.ital = true;
      else if (n === 4) st.ul = true;
      else if (n === 7) st.inv = true;
      else if (n === 22) { st.bold = false; st.faint = false; }
      else if (n === 23) st.ital = false;
      else if (n === 24) st.ul = false;
      else if (n === 27) st.inv = false;
      else if (n >= 30 && n <= 37) st.fg = base16[n - 30];
      else if (n >= 90 && n <= 97) st.fg = base16[n - 90 + 8];
      else if (n >= 40 && n <= 47) st.bg = base16[n - 40];
      else if (n >= 100 && n <= 107) st.bg = base16[n - 100 + 8];
      else if (n === 39) st.fg = undefined;
      else if (n === 49) st.bg = undefined;
      else if (n === 38 || n === 48) {
        let col;
        if (p[i + 1] === 5) { col = c256(p[i + 2]); i += 2; }
        else if (p[i + 1] === 2) { col = `rgb(${p[i + 2]},${p[i + 3]},${p[i + 4]})`; i += 4; }
        if (n === 38) st.fg = col; else st.bg = col;
      }
    }
  }
  buf += text.slice(last);
  flush();
  return out;
}

const lines = convert(raw);
const html = `<!doctype html><html><head><meta charset="utf-8"><style>
  body { margin:0; background:#1a1b26; padding:28px; display:inline-block; }
  .win { background:#24273a; border-radius:10px; box-shadow:0 12px 40px rgba(0,0,0,.5); overflow:hidden; border:1px solid #363a4f; }
  .bar { height:34px; background:#1e2030; display:flex; align-items:center; padding:0 14px; gap:8px; position:relative; }
  .dot { width:12px; height:12px; border-radius:50%; }
  .t { position:absolute; left:0; right:0; text-align:center; color:#6e738d; font:13px -apple-system, "Segoe UI", sans-serif; }
  pre { margin:0; padding:12px 14px 14px; color:#cad3f5; font-family:"DejaVu Sans Mono", "Menlo", monospace; font-size:14px; line-height:1.2; }
  pre span { white-space:pre; }
</style></head><body><div class="win"><div class="bar"><div class="dot" style="background:#ed8796"></div><div class="dot" style="background:#eed49f"></div><div class="dot" style="background:#a6da95"></div><div class="t">${esc(title)}</div></div><pre>${lines}</pre></div></body></html>`;

(async () => {
  const browser = await chromium.launch();
  const page = await browser.newPage({ deviceScaleFactor: Number(process.env.SCALE || 1) });
  await page.setContent(html);
  const el = await page.$('body');
  await el.screenshot({ path: output });
  await browser.close();
})();
