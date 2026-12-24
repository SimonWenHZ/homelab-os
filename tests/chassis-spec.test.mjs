import test from "node:test";
import assert from "node:assert/strict";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { createServer } from "vite";

// A measured enclosure (here the GK41: 136 x 121 x 35, 15 mm plan corners) must be built
// from four flat walls joined by quarter cylinders on the vertical edges — the corners
// curve in plan, the lid and the base stay flat and meet the walls on a hard edge.
test("a measured chassis rounds the vertical edges and keeps the lid flat", async (t) => {
  const vite = await createServer({
    configFile: false,
    appType: "custom",
    optimizeDeps: { noDiscovery: true },
    esbuild: { jsx: "automatic" },
    server: { middlewareMode: true, watch: null, hmr: false, ws: false },
  });
  t.after(() => vite.close());
  const { N150Chassis } = await vite.ssrLoadModule("/src/components/N150Chassis.tsx");

  const spec = {
    model: "GK41",
    plate: "MINISFORUM",
    widthMm: 136,
    depthMm: 121,
    heightMm: 35,
    cornerMm: 15,
    louvres: 22,
    cooling: "blower",
    front: [],
    rear: [],
    sides: [],
  };
  const html = renderToStaticMarkup(createElement(N150Chassis, { size: 132, chassis: spec }));

  // Four corners, eight facets each, closing the four walls into a rounded plan.
  assert.equal(html.match(/class="bk-facet"/g)?.length, 32);
  // The reference box's lid round-over band has no place on a flat-topped case.
  assert.doesNotMatch(html, /class="bk-edge"|class="bk-vent"/);
  // Lid and base span the whole plan; each end panel and each rail shows its flat centre.
  assert.match(html, /viewBox="0 0 136 121"/);
  assert.match(html, /viewBox="15 0 106 35"/);
  assert.match(html, /viewBox="15 0 91 35"/);

  // The measured radius reaches the drawing instead of being clamped to the reference lid:
  // 15 mm is 98.82 px on the 896 px box, so a facet chord is 2*98.82*sin(5.625deg) + 0.5.
  const chord = Number(html.match(/class="bk-facet" style="width:([\d.]+)px/)?.[1]);
  assert.ok(Math.abs(chord - 19.87) < 0.06, `facet chord ${chord}`);

  // Turning the case shows the lid from underneath, which would mirror the plate text,
  // so the silkscreen exists twice and CSS picks the copy that stays readable.
  assert.match(html, /data-plate="up"/);
  // The plate sits dead centre on the lid (44.2 x 34.8 mm measured on the real GK41),
  // so the mirrored copy turns about the lid's own centre.
  assert.match(html, /<rect x="45\.9" y="43\.0[0-9]+" width="44\.19[0-9]*" height="34\.84[0-9]*" fill="#15171a">/);
  assert.doesNotMatch(html, /<rect x="45\.9"[^>]*rx=/);
  // White silkscreen, italic and letter-spaced to fill the plate, with only the F's
  // upper left in red.
  assert.match(html, /textLength="40\.5[0-9]*"/);
  assert.match(html, /fill="#d0021b"/);
  assert.match(html, /data-plate="down"[^>]*transform="rotate\(180 68 60\.5\)"/);
});
