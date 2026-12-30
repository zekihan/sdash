import assert from "node:assert/strict";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { runnerImport } from "vite";

const root = fileURLToPath(new URL("../", import.meta.url));
const { module: { KubernetesDetail, ProxmoxDetail, TrueNASDetail, PbsDetail } } =
  await runnerImport("/src/components/ClusterWidgets.tsx", { root });

const kubernetes = {
  nodes: [], podsNotReady: [], deploymentsNotReady: [],
  argo: { available: false, attention: [] },
  metrics: { available: false }, longhorn: { available: false },
};
const proxmox = { nodes: [], storage: [], stoppedGuests: [] };

for (const [component, prop, summary, expected] of [
  [KubernetesDetail, "kube", kubernetes, /All workloads ready/],
  [ProxmoxDetail, "proxmox", proxmox, /Everything is running/],
  [TrueNASDetail, "truenas", { pools: [] }, /pools/],
  [PbsDetail, "pbs", { datastores: [] }, /datastores/],
]) {
  test(`expanded ${prop} details disappear when an API refresh reports unavailable`, () => {
    const render = (available) => renderToStaticMarkup(createElement(component, {
      [prop]: { ...summary, available },
      actions: { actionsEnabled: false },
    }));

    assert.match(render(true), expected);
    assert.equal(render(false), "");
  });
}
