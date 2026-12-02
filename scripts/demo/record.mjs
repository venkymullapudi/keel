// Records README GIFs from *real* keel runs against the demo repo.
//
//   node scripts/demo/record.mjs            # all scenes
//   node scripts/demo/record.mjs radar ui   # some scenes
//
// Needs: keel on PATH, Playwright, ffmpeg.
import { createRequire } from "node:module";
const { chromium } = createRequire(import.meta.url)("playwright");
import { execSync, spawn } from "node:child_process";
import { mkdtempSync, mkdirSync, readdirSync, rmSync, statSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, dirname } from "node:path";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const root = join(here, "..", "..");
const out = join(root, "docs");
const W = 960, H = 560;

const edit = {
  sso: `python3 - <<'P'
p='auth/login.go'; s=open(p).read()
s=s.replace('	if user == "" || pass == "" {','	if ssoUser(user) {\\n\\t\\treturn nil\\n\\t}\\n	if user == "" || pass == "" {')
s+='\\nfunc ssoUser(user string) bool { return false }\\n'
open(p,'w').write(s)
P`,
};

const scenes = {
  radar: [
    { cmd: `keel start "Add Google SSO" -p "Let Login accept SSO users" --agent cursor` },
    { say: "# cursor edits auth/login.go …", run: edit.sso },
    { cmd: "keel radar" },
  ],
  test: [
    { run: `keel start "Add Google SSO" -p "Let auth.Login accept Google SSO users" --agent cursor >/dev/null && ${edit.sso}` },
    { cmd: "keel test" },
    { cmd: "keel ship" },
  ],
  why: [
    { run: `keel start "Add Google SSO" -p "Let auth.Login accept Google SSO users; keep passwords working" --agent cursor >/dev/null && ${edit.sso}` },
    { cmd: `keel commit -a -m "auth: Google SSO" -p "skip the password check for SSO users"` },
    { cmd: "keel why auth/login.go:10" },
    { cmd: "keel log -n 3" },
  ],
  advise: [
    { cmd: "keel advise" },
  ],
  setup: [
    { cmd: "keel-setup --yes --print" },
    { cmd: "keel-setup --list | head -8" },
  ],
  integrations: [
    { cmd: "keel doctor" },
    { cmd: "keel ci init gitlab" },
  ],
};

function sh(cmd, cwd) {
  try {
    return execSync(cmd, { cwd, shell: "/bin/bash", env: { ...process.env, KEEL_COLOR: "1", GIT_CONFIG_GLOBAL: "/dev/null" }, encoding: "utf8", stdio: ["ignore", "pipe", "pipe"] });
  } catch (e) {
    return (e.stdout || "") + (e.stderr || "");
  }
}

function freshRepo() {
  const d = mkdtempSync(join(tmpdir(), "keel-demo-"));
  execSync(`${join(here, "setup.sh")} ${d}/shop`, { stdio: "inherit" });
  return `${d}/shop`;
}

const esc = s => s.replace(/[&<>]/g, c => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;" }[c]));
function ansi(s) {
  let open = 0, html = "";
  for (const part of s.split(/(\x1b\[[0-9;]*m)/)) {
    const m = part.match(/^\x1b\[([0-9;]*)m$/);
    if (!m) { html += esc(part); continue; }
    for (const code of m[1].split(";")) {
      if (code === "0" || code === "") { html += "</span>".repeat(open); open = 0; }
      else { html += `<span class="c${code}">`; open++; }
    }
  }
  return html + "</span>".repeat(open);
}

function termPage(steps) {
  return `<!doctype html><meta charset=utf-8><style>
  html,body{margin:0;background:#0b0d12;height:100%}
  .win{position:absolute;inset:18px;border-radius:12px;background:#12151c;box-shadow:0 0 0 1px #262b36;overflow:hidden;display:flex;flex-direction:column}
  .bar{height:34px;display:flex;align-items:center;gap:8px;padding:0 14px;background:#171b24;border-bottom:1px solid #222733;font:12px Inter,sans-serif;color:#7d8597}
  .bar i{width:11px;height:11px;border-radius:50%;display:inline-block}
  .bar span{margin-left:auto;margin-right:auto;transform:translateX(-24px)}
  pre{margin:0;padding:16px 20px;font:14.5px/1.5 "DejaVu Sans Mono",monospace;color:#d6dae3;white-space:pre-wrap;flex:1;overflow:hidden}
  .p{color:#7aa2f7}.say{color:#6b7280;font-style:italic}
  .c1{font-weight:700;color:#f3f4f6}.c2{color:#7d8597}.c31{color:#f87171}.c32{color:#4ade80}.c33{color:#fbbf24}.c34{color:#a78bfa}.c36{color:#67e8f9}
  .cur{display:inline-block;width:8px;height:17px;background:#7aa2f7;vertical-align:-3px;animation:b 1s steps(1) infinite}@keyframes b{50%{opacity:0}}
  </style><div class=win><div class=bar><i style="background:#ff5f57"></i><i style="background:#febc2e"></i><i style="background:#28c840"></i><span>~/shop — keel</span></div><pre id=t></pre></div>
  <script>
  const steps=${JSON.stringify(steps)};
  const t=document.getElementById('t'); const sleep=ms=>new Promise(r=>setTimeout(r,ms));
  const scroll=()=>{t.scrollTop=t.scrollHeight};
  (async()=>{
    await sleep(500);
    for(const s of steps){
      const line=document.createElement('div'); t.appendChild(line);
      if(s.say){ line.className='say'; for(const ch of s.say){ line.textContent+=ch; await sleep(18);} await sleep(700); continue; }
      line.innerHTML='<span class=p>❯ </span>'; const c=document.createElement('span'); line.appendChild(c);
      const cur=document.createElement('span'); cur.className='cur'; line.appendChild(cur);
      for(const ch of s.cmd){ c.textContent+=ch; await sleep(s.cmd.length>60?14:32); }
      await sleep(350); cur.remove();
      const o=document.createElement('div'); o.innerHTML=s.html; t.appendChild(o);
      o.style.opacity=0; await sleep(60); o.style.transition='opacity .15s'; o.style.opacity=1; scroll();
      await sleep(Math.min(4200, 1400 + s.lines*110));
      t.appendChild(document.createElement('br')); scroll();
    }
    const end=document.createElement('div'); end.innerHTML='<span class=p>❯ </span><span class=cur></span>'; t.appendChild(end); scroll();
    await sleep(1800); window.done=true;
  })();
  </script>`;
}

async function record(name, html, url, drive, fps = 12, colors = 96) {
  const dir = mkdtempSync(join(tmpdir(), "keel-vid-"));
  const browser = await chromium.launch();
  const ctx = await browser.newContext({ viewport: { width: W, height: H }, recordVideo: { dir, size: { width: W, height: H } } });
  const page = await ctx.newPage();
  if (html) await page.setContent(html);
  else await page.goto(url);
  if (drive) await drive(page);
  else await page.waitForFunction(() => window.done === true, null, { timeout: 120000 });
  await ctx.close(); await browser.close();
  const vid = join(dir, readdirSync(dir).find(f => f.endsWith(".webm")));
  const gif = join(out, `${name}.gif`);
  // trim the blank first frames, build a palette for crisp text
  execSync(`ffmpeg -y -loglevel error -ss 0.4 -i ${vid} -vf "fps=${fps},scale=${W}:-1:flags=lanczos,split[a][b];[a]palettegen=max_colors=${colors}:stats_mode=diff[p];[b][p]paletteuse=dither=none:diff_mode=rectangle" ${gif}`);
  rmSync(dir, { recursive: true, force: true });
  console.log(`✓ docs/${name}.gif  ${(statSync(gif).size / 1024).toFixed(0)} KB`);
}

async function terminalScene(name) {
  const repo = freshRepo();
  const steps = [];
  for (const s of scenes[name]) {
    if (s.run) sh(s.run, repo);
    if (s.say) steps.push({ say: s.say });
    if (s.cmd) {
      const o = sh(s.cmd, repo).replace(/\s+$/, "");
      steps.push({ cmd: s.cmd, html: ansi(o), lines: o.split("\n").length });
    }
  }
  await record(name, termPage(steps));
}

async function uiScene() {
  const repo = freshRepo();
  sh(`keel start "Add Google SSO" -p "Let auth.Login accept Google SSO users; keep password login working" --agent cursor --scope auth/ >/dev/null && ${edit.sso}
keel commit -a -m "auth: Google SSO" -p "skip the password check for SSO users" >/dev/null`, repo);
  sh(`printf 'package auth\\n\\n// sso helpers\\n' > auth/sso.go`, repo);
  const port = 7900 + Math.floor(Math.random() * 90);
  const srv = spawn("keel", ["ui", "--addr", `127.0.0.1:${port}`], { cwd: repo, stdio: "ignore" });
  await new Promise(r => setTimeout(r, 800));
  try {
    await record("dashboard", null, `http://127.0.0.1:${port}/`, async page => {
      // discrete jumps instead of smooth scrolling: far fewer unique frames
      const jump = y => page.evaluate(y => window.scrollTo(0, y), y);
      await page.emulateMedia({ colorScheme: "light" });
      await page.waitForSelector(".big");
      await page.waitForTimeout(2400);
      await jump(420); await page.waitForTimeout(2000);
      await jump(9999); await page.waitForTimeout(2000);
      await jump(0); await page.emulateMedia({ colorScheme: "dark" });
      await page.waitForTimeout(2400);
    }, 8, 64);
    // a still for the README / social card
    const browser = await chromium.launch();
    const page = await browser.newPage({ viewport: { width: 1200, height: 900 }, deviceScaleFactor: 2 });
    await page.emulateMedia({ colorScheme: "light" });
    await page.goto(`http://127.0.0.1:${port}/`);
    await page.waitForSelector(".big"); await page.waitForTimeout(400);
    await page.screenshot({ path: join(out, "dashboard.png"), fullPage: true });
    await browser.close();
    console.log("✓ docs/dashboard.png");
  } finally { srv.kill(); }
}

mkdirSync(out, { recursive: true });
const want = process.argv.slice(2);
const all = [...Object.keys(scenes), "ui"];
for (const name of want.length ? want : all) {
  if (name === "ui") await uiScene();
  else await terminalScene(name);
}
