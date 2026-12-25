import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { createServer } from "vite";
import { createLiveBaseSnapshot } from "../src/engine/liveAdapter.ts";

test("global search finds in-memory devices, ports, proxies, containers and pages without new requests", async t => {
  const vite = await createServer({
    configFile: false, appType: "custom", optimizeDeps: { noDiscovery: true }, esbuild: { jsx: "automatic" },
    server: { middlewareMode: true, watch: null, hmr: false, ws: false },
  });
  t.after(() => vite.close());
  const { searchIndex, searchItems } = await vite.ssrLoadModule("/src/components/GlobalSearch.tsx");
  const snap = createLiveBaseSnapshot();
  snap.clients = [{ id: "c1", name: "iPhone", alias: "客厅电视", model: "Xiaomi TV S85", hostname: "tv", ip: "192.0.2.50", mac: "AA:BB:CC:00:11:22" }];
  snap.proxyGroups = [{ id: "g1", name: "US-Own", icon: "", selected: "US1 Reality", options: ["US1 Reality", "DIRECT"], mode: "select" }];
  snap.docker = [{ id: "d1", name: "caddy", image: "caddy:2", stack: "edge" }];
  const index = searchIndex(snap);
  const first = q => searchItems(index, q)[0];
  // Alias, model, IP and MAC all reach the same device detail.
  for (const q of ["客厅", "s85", "192.0.2.50", "aa:bb:cc"]) assert.deepEqual(first(q).target, { kind: "device", clientId: "c1" }, q);
  assert.equal(first("US1 Reality").group, "节点");
  assert.deepEqual(first("US-Own").target, { kind: "page", module: "proxy", tab: "policy" });
  assert.deepEqual(first("caddy").target, { kind: "page", module: "docker" });
  assert.deepEqual(first("射频").target, { kind: "page", module: "hardware", tab: "radio" });
  assert.equal(searchItems(index, "外观")[0].target.module, "settings");
  assert.deepEqual(searchItems(index, "zzzz-no-match"), []);
  assert.ok(searchItems(index, "").every(item => item.group === "页面"));
  const source = readFileSync(new URL("../src/components/GlobalSearch.tsx", import.meta.url), "utf8");
  assert.doesNotMatch(source, /fetch\(/);
  assert.match(source, /hl-search-history-v1/);
  assert.match(source, /e\.key === "\/"/);
  assert.match(source, /e\.metaKey !== e\.ctrlKey && !e\.shiftKey && !e\.altKey && e\.key\.toLowerCase\(\) === "k"/);
});

test("search history saved before sections had an address opens the right section", async t => {
  const vite = await createServer({
    configFile: false, appType: "custom", optimizeDeps: { noDiscovery: true }, esbuild: { jsx: "automatic" },
    server: { middlewareMode: true, watch: null, hmr: false, ws: false },
  });
  t.after(() => { delete globalThis.window; return vite.close(); });
  const old = (id, module, store) => ({ id, label: id, group: "页面", target: { kind: "page", module, ...(store ? { store } : {}) } });
  const saved = JSON.stringify([
    old("page:files", "drive", ["hl-nav-drive", "files"]),
    old("page:settings-remote", "settings", ["hl-nav-settings", "remote"]),
    old("page:settings-console", "settings", ["hl-nav-settings", "console"]),
    old("page:dhcp", "settings"),
    old("page:docker", "docker"),
  ]);
  const { readSearchHistory } = await vite.ssrLoadModule("/src/components/GlobalSearch.tsx");
  globalThis.window = { localStorage: { getItem: () => saved } };
  // "远程与 HTTPS" pointed at the removed VPN section, so it is dropped as stale.
  assert.deepEqual(readSearchHistory().map(x => x.target.tab), ["files", "system", "lan", undefined]);
});
