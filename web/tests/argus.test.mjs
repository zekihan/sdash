import assert from "node:assert/strict";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { runnerImport } from "vite";

const root = fileURLToPath(new URL("../", import.meta.url));
const { module: { ArgusDetail } } = await runnerImport("/src/components/ClusterWidgets.tsx", { root });

test("Argus shows failing and recovered checks together with their failure history", () => {
  const since = "2026-12-01T11:47:00Z";
  const lastFailureAt = "2026-12-01T11:48:00Z";
  const html = renderToStaticMarkup(createElement(ArgusDetail, {
    argus: {
      available: true,
      endpoints: [
        {
          name: "monitoring/db",
          group: "longhorn/volumes",
          up: false,
          latencyMs: null,
          uptime: null,
          lastFailureAt: null,
          failures: [{ dimension: "robustness", reason: "degraded", since }],
        },
        {
          name: "web",
          group: "probes/core",
          up: true,
          latencyMs: 5.25,
          uptime: 99.2,
          lastFailureAt,
        },
      ],
    },
  }));

  assert.match(html, /monitoring\/db/);
  assert.match(html, /robustness: degraded/);
  assert.ok(html.includes(`dateTime="${since}"`));
  assert.match(html, />web</);
  assert.ok(html.includes(`dateTime="${lastFailureAt}"`));
  assert.match(html, /99\.2%/);
  assert.doesNotMatch(html, /NaN|0\.0%/);
});
