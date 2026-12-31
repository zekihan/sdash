import assert from "node:assert/strict";
import test from "node:test";
import { createDashboardLoader, dashboardFilter, dashboardServices } from "../src/lib/dashboardLoader.ts";

function dashboard(title, state, entity = "light.room") {
  const service = {
    key: "room",
    health: state && { state },
    widget: { type: "homeassistant", options: { entities: [entity] } },
  };
  return { settings: { title }, groups: [{ services: [service] }], features: { widgets: true } };
}

function fixture(dashboards, snapshots = []) {
  const titles = [];
  const changes = [];
  const health = [];
  const loader = createDashboardLoader(
    { dashboard: () => dashboards.shift(), health: () => snapshots.shift() },
    (data, changed) => {
      titles.push(data.settings.title);
      changes.push(changed);
    },
    (snapshot) => health.push(snapshot),
  );
  return { loader, titles, changes, health };
}

test("a late configuration cannot replace the current groups, title or health", async () => {
  const earlier = Promise.withResolvers();
  const { loader, titles, health } = fixture([earlier.promise, dashboard("Current", "up")]);
  const slow = loader.loadDashboard();
  await loader.loadDashboard();
  earlier.resolve(dashboard("Old", "down"));
  assert.equal(await slow, null);
  assert.deepEqual(titles, ["Current"]);
  assert.deepEqual(health, [{ room: { state: "up" } }]);
});

test("a live round supersedes both pending HTTP snapshots without losing the configuration", async () => {
  const config = Promise.withResolvers();
  const manual = Promise.withResolvers();
  const { loader, titles, health } = fixture([config.promise], [manual.promise]);
  const loading = loader.loadDashboard();
  const refreshing = loader.loadHealth();
  loader.receiveHealth({ room: { state: "up" } });
  config.resolve(dashboard("New", "down"));
  manual.resolve({ room: { state: "down" } });
  await Promise.all([loading, refreshing]);

  assert.deepEqual(titles, ["New"]);
  assert.deepEqual(health, [{ room: { state: "up" } }]);
});

test("a newer dashboard replaces its old health seed and notices changed widget options", async () => {
  const { loader, changes, health } = fixture([
    dashboard("Original", "down"),
    dashboard("Rename", "up"),
    dashboard("Replacement", undefined, "light.other"),
  ]);
  await loader.loadDashboard();
  await loader.loadDashboard();
  await loader.loadDashboard();

  assert.deepEqual(changes, [false, false, true]);
  assert.deepEqual(health, [{ room: { state: "down" } }, { room: { state: "up" } }, {}]);
});

test("cards and counts use only the latest snapshot for current services", () => {
  const original = dashboard("Original", "down");
  const { services, statuses } = dashboardServices(original, { removed: { state: "down" } });
  assert.equal(services[0].health, undefined);
  assert.deepEqual(statuses, {});
});

test("a late event cannot move an HTTP health reading backwards or restore removed keys", async () => {
  const current = { state: "up", checkedAt: "2026-12-01T12:00:02Z" };
  const previous = { state: "down", checkedAt: "2026-12-01T12:00:01Z" };
  const { loader, health } = fixture([], [{ room: current, retired: previous }]);
  await loader.loadHealth();
  loader.receiveHealth({ room: previous });
  assert.deepEqual(health.at(-1), { room: current });
  loader.receiveHealth({});
  assert.deepEqual(health.at(-1), {});
});

test("stream resync only reloads service widgets when the definitions changed", async () => {
  const { loader } = fixture([
    dashboard("Original", "up"),
    dashboard("Original", "up"),
    dashboard("New", "up", "light.other"),
  ]);
  let requests = 0;
  const reload = () => { requests++; };
  await loader.loadDashboard();
  await loader.loadDashboard(reload);
  assert.equal(requests, 0);
  await loader.loadDashboard(reload);
  assert.equal(requests, 1);
});

test("reload preserves existing filters and clears selections with no matching control", () => {
  const data = dashboard("Current", "up");
  data.groups[0].key = "media";
  data.features.health = true;
  const group = { group: "media", downOnly: false };
  const down = { group: "all", downOnly: true };
  const all = { group: "all", downOnly: false };

  assert.deepEqual(dashboardFilter(data, group), group);
  assert.deepEqual(dashboardFilter(data, down), down);
  data.groups[0].key = "library";
  data.features.health = false;
  assert.deepEqual(dashboardFilter(data, group), all);
  assert.deepEqual(dashboardFilter(data, down), all);
});
