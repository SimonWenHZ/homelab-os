import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";

const root = process.cwd();
const srcRoot = path.join(root, "src");

function walkFiles(dir, exts) {
  const out = [];
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) out.push(...walkFiles(full, exts));
    else if (exts.some((ext) => entry.name.endsWith(ext))) out.push(full);
  }
  return out;
}

test("ARCH01: zero unreachable files exist under src/ from main.tsx", () => {
  const all = walkFiles(srcRoot, [".ts", ".tsx", ".css"])
    .filter((f) => !f.endsWith(".d.ts"))
    .map((f) => path.relative(srcRoot, f));

  const visited = new Set();
  const queue = ["main.tsx"];
  const exts = ["", ".ts", ".tsx", ".css", "/index.ts", "/index.tsx"];

  const resolveImport = (from, spec) => {
    if (!spec.startsWith(".")) return null;
    const base = path.resolve(srcRoot, path.dirname(from), spec);
    for (const ext of exts) {
      const cand = base + ext;
      if (fs.existsSync(cand) && fs.statSync(cand).isFile()) {
        return path.relative(srcRoot, cand);
      }
    }
    return null;
  };

  while (queue.length > 0) {
    const cur = queue.shift();
    if (visited.has(cur)) continue;
    visited.add(cur);
    const txt = fs.readFileSync(path.join(srcRoot, cur), "utf8");
    const re = /(?:from\s+["']([^"']+)["']|import\s*\(\s*["']([^"']+)["']\s*\)|import\s+["']([^"']+)["']|@import\s+["']([^"']+)["'])/g;
    let m;
    while ((m = re.exec(txt))) {
      const spec = m[1] || m[2] || m[3] || m[4];
      const resolved = resolveImport(cur, spec);
      if (resolved && !visited.has(resolved)) queue.push(resolved);
    }
  }

  const dead = all.filter((f) => !visited.has(f));
  assert.deepEqual(dead, [], `Found unreachable dead files in src/: ${dead.join(", ")}`);
});

test("ARCH02: zero test files reference deleted V4 modules", () => {
  const forbidden = [
    "ClientsView", "DashboardView", "SpeedLabView", "SpeedGauge", "ClientDetailPage",
    "components/DockerView", "HardwareStorageView", "ProxySuiteView", "TopologyView", "RadioManagerView",
    "SettingsView", "MobileDock", "MobilePageTabs", "AnomalySummary", "WifiCheckup",
    "IspQuickStatus", "HealthChart", "KernelTools", "ToolsDrawer",
  ];
  const testDir = path.join(root, "tests");
  for (const file of fs.readdirSync(testDir)) {
    if (!file.endsWith(".test.mjs") || file === "architecture-guards.test.mjs") continue;
    const txt = fs.readFileSync(path.join(testDir, file), "utf8");
    for (const name of forbidden) {
      assert.equal(txt.includes(name), false, `${file} still references deleted V4 module ${name}`);
    }
  }
});

test("ARCH03: fetch(), XMLHttpRequest, and EventSource are strictly confined to src/lib/http.ts", () => {
  const files = walkFiles(srcRoot, [".ts", ".tsx"]);
  const offenders = [];
  for (const f of files) {
    const rel = path.relative(srcRoot, f);
    if (rel === path.join("lib", "http.ts")) continue;
    const txt = fs.readFileSync(f, "utf8");
    if (/\bfetch\s*\(/.test(txt)) offenders.push(`${rel}: fetch(`);
    if (/\bnew\s+XMLHttpRequest\b/.test(txt)) offenders.push(`${rel}: new XMLHttpRequest`);
    if (/\bnew\s+EventSource\b/.test(txt)) offenders.push(`${rel}: new EventSource`);
  }
  assert.deepEqual(offenders, [], `Direct network transport outside src/lib/http.ts: ${offenders.join(", ")}`);
});

test("ARCH04: zero hardcoded home LAN IPs or real AP MACs in src/", () => {
  const files = walkFiles(srcRoot, [".ts", ".tsx"]);
  const offenders = [];
  // Any full MAC that is not locally administered (02, 06, 0A, 0E ...) is a real device.
  const forbidden = /\b192\.168\.31\.\d+|\b[0-9A-F][014589CD](?::[0-9A-F]{2}){5}\b/i;
  for (const f of files) {
    const rel = path.relative(srcRoot, f);
    const txt = fs.readFileSync(f, "utf8");
    if (forbidden.test(txt)) offenders.push(rel);
  }
  assert.deepEqual(offenders, [], `Hardcoded real home IP/MAC found in src/: ${offenders.join(", ")}`);
});

test("ARCH05: zero legacy CSS tokens remain anywhere in src/", () => {
  const files = walkFiles(srcRoot, [".ts", ".tsx", ".css"]);
  const offenders = [];
  const legacyRe = /--(?:bg-(?:app|surface|subtle|muted|hover|selected|topbar)|text-(?:primary|secondary|muted)|border-(?:hairline|subtle|strong)|unifi-(?:blue|green|amber|red|up|down)|traffic-(?:up|down)|u5-(?:dl|ul|err))\b/;
  for (const f of files) {
    const txt = fs.readFileSync(f, "utf8");
    if (legacyRe.test(txt)) offenders.push(path.relative(srcRoot, f));
  }
  assert.deepEqual(offenders, [], `Legacy CSS tokens found: ${offenders.join(", ")}`);
});

test("ARCH06: single-source typography scale has zero <11px or half-pixel font sizes", () => {
  const files = walkFiles(srcRoot, [".ts", ".tsx", ".css"]);
  const offenders = [];
  const badFontRe = /(?:text-\[(?:9|9\.5|10|10\.5|11\.5|12\.5|13\.5|14\.5|15\.5)px\]|font-size:\s*(?:9|9\.5|10|10\.5|11\.5|12\.5|13\.5|14\.5|15\.5)px)/;
  for (const f of files) {
    const txt = fs.readFileSync(f, "utf8");
    if (badFontRe.test(txt)) offenders.push(path.relative(srcRoot, f));
  }
  assert.deepEqual(offenders, [], `Off-scale font sizes found: ${offenders.join(", ")}`);
});

test("ARCH07: zero native <select> elements in src/components/", () => {
  const files = walkFiles(path.join(srcRoot, "components"), [".tsx"]);
  const offenders = [];
  for (const f of files) {
    const txt = fs.readFileSync(f, "utf8");
    if (/<select\b/.test(txt)) offenders.push(path.relative(srcRoot, f));
  }
  assert.deepEqual(offenders, [], `Native <select> found: ${offenders.join(", ")}`);
});

test("ARCH08: bidirectional token integrity (every token in tokens.css is used AND every var(--u5-*/--rate-*) is defined)", () => {
  const tokensPath = path.join(srcRoot, "styles", "tokens.css");
  const tokensTxt = fs.readFileSync(tokensPath, "utf8");
  const defined = [...new Set([...tokensTxt.matchAll(/^\s*(--[\w-]+):/gm)].map((m) => m[1]))];
  const definedSet = new Set(defined);
  const srcFiles = walkFiles(srcRoot, [".ts", ".tsx", ".css"]);
  const allCode = srcFiles
    .filter((f) => f !== tokensPath)
    .map((f) => fs.readFileSync(f, "utf8"))
    .join("\n");
  const unused = defined.filter((tok) => {
    const useRe = new RegExp(`var\\(${tok}\\b`);
    return !useRe.test(allCode) && !useRe.test(tokensTxt);
  });
  assert.deepEqual(unused, [], `Unused CSS tokens in tokens.css: ${unused.join(", ")}`);

  const undefinedRefs = [];
  for (const f of srcFiles) {
    const rel = path.relative(srcRoot, f);
    const txt = fs.readFileSync(f, "utf8");
    for (const m of txt.matchAll(/var\((--(?:u5|rate)-[a-z0-9-]+)\b/g)) {
      if (!definedSet.has(m[1])) undefinedRefs.push(`${rel}: ${m[1]}`);
    }
  }
  assert.deepEqual([...new Set(undefinedRefs)], [], `Undefined CSS token references: ${undefinedRefs.join(", ")}`);
});

test("ARCH09: zero giant React component functions (>360 lines or >8 useState) outside pure SVG assets", () => {
  const SVG_ASSET_FILES = new Set(["components/HardwareGlyph.tsx", "components/N150ExplodedView.tsx"]);
  const violations = [];
  for (const file of walkFiles(srcRoot, [".tsx"])) {
    const rel = path.relative(srcRoot, file).replace(/\\/g, "/");
    if (SVG_ASSET_FILES.has(rel)) continue;
    const lines = fs.readFileSync(file, "utf8").split("\n");
    for (let i = 0; i < lines.length; i++) {
      const m = lines[i].match(
        /^(?:export\s+)?(?:default\s+)?(?:async\s+)?function\s+([A-Z]\w*)|^(?:export\s+)?const\s+([A-Z]\w*)\s*=\s*(?:memo\()?(?:function\s*\w*\s*\(|\()/,
      );
      if (!m) continue;
      const name = m[1] || m[2];
      let depth = 0;
      let started = false;
      let end = i;
      for (let j = i; j < lines.length; j++) {
        for (const ch of lines[j]) {
          if (ch === "{") {
            depth++;
            started = true;
          } else if (ch === "}") {
            depth--;
          }
        }
        if (started && depth === 0) {
          end = j;
          break;
        }
      }
      const len = end - i + 1;
      const body = lines.slice(i, end + 1).join("\n");
      const states = (body.match(/\buseState\s*[<(]/g) || []).length;
      if (len > 360 || states > 8) {
        violations.push(`${rel}:${i + 1} ${name} (${len}L, ${states} useState)`);
      }
    }
  }
  assert.deepEqual(violations, [], `Giant components found:\n${violations.join("\n")}`);
});

test("ARCH10b: index.html fixes the layer order before React can insert a component's styles", () => {
  const html = fs.readFileSync(path.join(srcRoot, "..", "index.html"), "utf8");
  const at = html.indexOf('<style data-precedence="layers" data-href="layers">@layer properties, theme, base, components, utilities;</style>');
  assert.ok(at > 0 && at < html.indexOf("<meta"), "without it the glass lens puts the components layer below base on every phone page");
});

test("ARCH10c: the phone dock steps aside while typing, or iOS lifts it over the form's button", () => {
  const css = fs.readFileSync(path.join(srcRoot, "styles/unifi-v5.css"), "utf8");
  assert.match(css, /body:has\(:is\(textarea, input[^{]*:focus\) \.u5-m-dock-wrap \{\s*visibility: hidden;/);
});

test("ARCH10: zero dead CSS classes in global stylesheets", () => {
  const code = walkFiles(srcRoot, [".ts", ".tsx"])
    .map((f) => fs.readFileSync(f, "utf8"))
    .concat([fs.readFileSync(path.join(root, "index.html"), "utf8")])
    .join("\n");
  const unused = [];
  for (const rel of [
    "src/index.css",
    "src/styles/foundation.css",
    "src/styles/unifi-v5.css",
    "src/styles/observe.css",
    "src/styles/tools.css",
    "src/styles/control.css",
    "src/components/n150.css",
    "src/components/v5/device-policy.css",
  ]) {
    const s = fs.readFileSync(path.join(root, rel), "utf8");
    const classes = new Set(
      [...s.matchAll(/\.([a-zA-Z_-][a-zA-Z0-9_-]*)/g)]
        .map((m) => m[1])
        .filter((c) => !/^(dark|hover|focus|active|disabled|open|on|off|ok|warn|bad|is-|bk-)/.test(c) && c.includes("-")),
    );
    for (const c of classes) {
      if (!code.includes(c)) unused.push(`${rel}:.${c}`);
    }
  }
  assert.deepEqual(unused, [], `Unused CSS classes found:\n${unused.join("\n")}`);
});

test("ARCH11: zero Tailwind palette bypasses, zero bg-gradient-*, zero default rounded-md/lg/xl/2xl, and zero business hex literals in src/", () => {
  const paletteOffenders = [];
  const gradOffenders = [];
  const radiusOffenders = [];
  const hexOffenders = [];
  const HEX_ASSET_ALLOWLIST = new Set([
    "components/ChassisLead.tsx",
    "components/ChassisSpec.tsx",
    "components/ContainerLogo.tsx",
    "components/FanRotor.tsx",
    "components/HardwareGlyph.tsx",
    "components/IspCarrierLogo.tsx",
    "components/N150Chassis.tsx",
    "components/N150ChassisTwin.tsx",
    "components/N150Defs.tsx",
    "components/N150ExplodedView.tsx",
    "components/v5/DomainBrandIcon.tsx",
    "components/v5/primitives/Charts.tsx",
    "data/ouiDatabase.ts",
    "features/speed/speedPosterBackdrop.ts",
    "features/speed/speedShareCanvas.ts",
    "features/topology/floorplan/FloorplanSvgCanvas.tsx",
    "utils/theme.ts",
  ]);
  const allPalettesRe = /\b(?:text|bg|border|ring)-(?:red|orange|amber|yellow|lime|green|emerald|teal|cyan|sky|blue|indigo|violet|purple|fuchsia|pink|rose|slate|gray|zinc|neutral|stone)-[0-9]+/;
  for (const f of walkFiles(srcRoot, [".ts", ".tsx"])) {
    const rel = path.relative(srcRoot, f).replace(/\\/g, "/");
    const lines = fs.readFileSync(f, "utf8").split("\n");
    lines.forEach((line, idx) => {
      if (allPalettesRe.test(line)) {
        paletteOffenders.push(`${rel}:${idx + 1}: ${line.trim()}`);
      }
      if (/\bbg-gradient-/.test(line)) {
        gradOffenders.push(`${rel}:${idx + 1}: ${line.trim()}`);
      }
      if (/\brounded-(?:md|lg|xl|2xl)\b/.test(line)) {
        radiusOffenders.push(`${rel}:${idx + 1}: ${line.trim()}`);
      }
      if (!HEX_ASSET_ALLOWLIST.has(rel) && /#[0-9a-fA-F]{3,8}\b/.test(line) && !/^\s*\/\//.test(line)) {
        hexOffenders.push(`${rel}:${idx + 1}: ${line.trim()}`);
      }
    });
  }
  assert.deepEqual(paletteOffenders, [], `Tailwind palette color bypasses:\n${paletteOffenders.join("\n")}`);
  assert.deepEqual(gradOffenders, [], `Forbidden bg-gradient-* found:\n${gradOffenders.join("\n")}`);
  assert.deepEqual(radiusOffenders, [], `Untokenized default rounded-md/lg/xl/2xl found:\n${radiusOffenders.join("\n")}`);
  assert.deepEqual(hexOffenders, [], `Business #hex literals outside SVG/brand/canvas assets:\n${hexOffenders.join("\n")}`);
});

test("ARCH12: canonical byte/rate formatters live solely in src/lib/format.ts", () => {
  const dupes = [];
  for (const f of walkFiles(srcRoot, [".ts", ".tsx"])) {
    const rel = path.relative(srcRoot, f).replace(/\\/g, "/");
    if (rel === "lib/format.ts") continue;
    const txt = fs.readFileSync(f, "utf8");
    for (const m of txt.matchAll(/(?:export\s+)?function\s+(fmtBytes|fmtBytesCompact|fmtMbps|fmtBpsRate|fmtGb|fmtDiskRate|fmtRate|fmtTrafficBytes)\s*\(/g)) {
      dupes.push(`${rel}: function ${m[1]}`);
    }
  }
  assert.deepEqual(dupes, [], `Duplicate formatters outside src/lib/format.ts: ${dupes.join(", ")}`);
});

test("ARCH13: zero manual X-HL-Confirm headers outside confirm/http and zero eslint-disable comments", () => {
  const confirmOffenders = [];
  const disableOffenders = [];
  for (const f of walkFiles(srcRoot, [".ts", ".tsx"])) {
    const rel = path.relative(srcRoot, f).replace(/\\/g, "/");
    const txt = fs.readFileSync(f, "utf8");
    if (rel !== "lib/confirm.ts" && rel !== "lib/http.ts" && /["']X-HL-Confirm["']/.test(txt)) {
      confirmOffenders.push(rel);
    }
    if (/eslint-disable/.test(txt)) {
      disableOffenders.push(rel);
    }
  }
  assert.deepEqual(confirmOffenders, [], `Manual X-HL-Confirm outside lib/confirm.ts: ${confirmOffenders.join(", ")}`);
  assert.deepEqual(disableOffenders, [], `eslint-disable comments found: ${disableOffenders.join(", ")}`);
});

test("ARCH14: zero inverted download-before-upload dual-rate readouts (↓ ... ↑) in JSX (single-line or multi-line)", () => {
  const offenders = [];
  for (const f of walkFiles(srcRoot, [".tsx"])) {
    const rel = path.relative(srcRoot, f).replace(/\\/g, "/");
    const lines = fs.readFileSync(f, "utf8").split("\n");
    for (let i = 0; i < lines.length; i++) {
      const line = lines[i];
      if (/^\s*\/\//.test(line)) continue;
      if (/↓[^↑\n]*↑/.test(line)) {
        offenders.push(`${rel}:${i + 1}: ${line.trim()}`);
        continue;
      }
      if (/↓/.test(line) && !/↑/.test(line)) {
        const windowStr = lines.slice(i + 1, i + 4).join(" ");
        if (/↑/.test(windowStr) && !/↓/.test(windowStr) && !/sort|asc|desc|ArrowDown|ArrowUp/i.test(line + windowStr)) {
          // Ensure this isn't the second half of an already-correct ↑ ... ↓ pair
          const prevStr = lines.slice(Math.max(0, i - 3), i).join(" ");
          if (!/↑/.test(prevStr)) {
            offenders.push(`${rel}:${i + 1} (multi-line): ${line.trim()}`);
          }
        }
      }
    }
  }
  assert.deepEqual(offenders, [], `Download-before-upload order violations:\n${offenders.join("\n")}`);
});

test("ARCH15: zero hardcoded home AP models, room names, area literals, or fabricated AP fallback labels in src/", () => {
  const offenders = [];
  const forbidden = /BE6500|RD15|北次卧|客厅|电视柜|ap-living|ap-bedroom|书房|厨房|卧室|玄关|客餐厅|走道|客卫|主卫|次卧|主卧|阳台|[0-9]+(?:\.[0-9]+)?m²|主 AP|子 AP/i;
  for (const f of walkFiles(srcRoot, [".ts", ".tsx"])) {
    const rel = path.relative(srcRoot, f).replace(/\\/g, "/");
    if (rel === "components/HardwareGlyph.tsx") continue;
    // The dictionary quotes the agent's own messages, which name the main AP by its role.
    const text = fs.readFileSync(f, "utf8");
    const lines = (rel === "i18n/server-en.ts" ? text.replaceAll("主 AP", "") : text).split("\n");
    lines.forEach((line, idx) => {
      if (forbidden.test(line)) {
        offenders.push(`${rel}:${idx + 1}: ${line.trim()}`);
      }
    });
  }
  assert.deepEqual(offenders, [], `Hardcoded home AP/room/area references found:\n${offenders.join("\n")}`);
});

test("ARCH16: zero full-snapshot useSnapshot() calls, zero bare catch {, and zero silent .catch(() => in src/", () => {
  const snapshotOffenders = [];
  const bareCatchOffenders = [];
  const silentDotCatchOffenders = [];
  for (const f of walkFiles(srcRoot, [".ts", ".tsx"])) {
    const rel = path.relative(srcRoot, f).replace(/\\/g, "/");
    const lines = fs.readFileSync(f, "utf8").split("\n");
    lines.forEach((line, idx) => {
      if (/\buseSnapshot\s*\(/.test(line)) {
        snapshotOffenders.push(`${rel}:${idx + 1}: ${line.trim()}`);
      }
      if (/\bcatch\s*\{/.test(line)) {
        bareCatchOffenders.push(`${rel}:${idx + 1}: ${line.trim()}`);
      }
      if (/\.catch\s*\(\s*\(\s*\)\s*=>/.test(line)) {
        silentDotCatchOffenders.push(`${rel}:${idx + 1}: ${line.trim()}`);
      }
    });
  }
  assert.deepEqual(snapshotOffenders, [], `Full-snapshot useSnapshot() calls found:\n${snapshotOffenders.join("\n")}`);
  assert.deepEqual(bareCatchOffenders, [], `Bare catch { blocks found:\n${bareCatchOffenders.join("\n")}`);
  assert.deepEqual(silentDotCatchOffenders, [], `Silent .catch(() => swallowers found:\n${silentDotCatchOffenders.join("\n")}`);
});

test("ARCH17: u5-m-card flattening to rounded-none on desktop must also clear border-0 (no sharp wireframe box)", () => {
  const offenders = [];
  for (const f of walkFiles(srcRoot, [".tsx"])) {
    const rel = path.relative(srcRoot, f).replace(/\\/g, "/");
    const lines = fs.readFileSync(f, "utf8").split("\n");
    lines.forEach((line, idx) => {
      if (line.includes("u5-m-card") && line.includes("rounded-none") && !line.includes("border-0")) {
        offenders.push(`${rel}:${idx + 1}: ${line.trim()}`);
      }
    });
  }
  assert.deepEqual(offenders, [], `u5-m-card with rounded-none missing border-0:\n${offenders.join("\n")}`);
});

test("ARCH18: Tailwind v4 font-size CSS vars must include explicit length: prefix", () => {
  const offenders = [];
  for (const f of walkFiles(srcRoot, [".ts", ".tsx"])) {
    const rel = path.relative(srcRoot, f).replace(/\\/g, "/");
    const lines = fs.readFileSync(f, "utf8").split("\n");
    lines.forEach((line, idx) => {
      if (/text-\[var\(--u5-fs-/.test(line)) {
        offenders.push(`${rel}:${idx + 1}: ${line.trim()}`);
      }
    });
  }
  assert.deepEqual(offenders, [], `Font-size token missing length: prefix compiles to color in Tailwind v4:\n${offenders.join("\n")}`);
});
