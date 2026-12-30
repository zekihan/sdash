import assert from "node:assert/strict";
import test from "node:test";
import { createWidgetLoader, createWidgetPoller } from "../src/lib/widgetLoader.ts";

test("a late widget response cannot overwrite a newer snapshot", async () => {
  const poll = Promise.withResolvers();
  const refresh = Promise.withResolvers();
  const responses = [poll.promise, refresh.promise];
  const applied = [];
  const load = createWidgetLoader(() => responses.shift(), (snapshot) => applied.push(snapshot));

  const polling = load();
  const refreshing = load();
  refresh.resolve("newer snapshot");
  await refreshing;
  poll.resolve("older snapshot");
  await polling;

  assert.deepEqual(applied, ["newer snapshot"]);
});

test("a widget can update while a newer request is pending or fails", async () => {
  const poll = Promise.withResolvers();
  const refresh = Promise.withResolvers();
  const responses = [poll.promise, refresh.promise, Promise.resolve("recovered snapshot")];
  const applied = [];
  const load = createWidgetLoader(() => responses.shift(), (snapshot) => applied.push(snapshot));

  const polling = load();
  const refreshing = load();
  poll.resolve("initial snapshot");
  await polling;
  assert.deepEqual(applied, ["initial snapshot"]);

  refresh.reject(new Error("widget unavailable"));
  await refreshing;
  assert.deepEqual(applied, ["initial snapshot"]);

  await load();
  assert.deepEqual(applied, ["initial snapshot", "recovered snapshot"]);
});

test("a poll for retired widget definitions cannot restore the old controls", async () => {
  const old = Promise.withResolvers();
  const replacement = Promise.withResolvers();
  const responses = [old.promise, replacement.promise];
  const applied = [];
  const load = createWidgetLoader(() => responses.shift(), (snapshot) => applied.push(snapshot));

  const polling = load();
  load.invalidate();
  const reloading = load();
  old.resolve("old control");
  await polling;
  assert.deepEqual(applied, [null]);

  replacement.resolve("new control");
  await reloading;
  assert.deepEqual(applied, [null, "new control"]);
});

test("resync keeps enabled polls on schedule and stops retired polls", (t) => {
  const original = globalThis.window;
  t.after(() => { globalThis.window = original; });
  const started = [];
  const stopped = [];
  globalThis.window = {
    setInterval(fn, interval) {
      started.push(interval);
      return started.length;
    },
    clearInterval(id) { stopped.push(id); },
  };
  const loader = () => createWidgetLoader(async () => ({}), () => {});
  const poll = createWidgetPoller([
    { feature: "system", intervalMs: 5000, load: loader() },
    { feature: "widgets", intervalMs: 30000, load: loader() },
    { feature: "widgets", intervalMs: 300000, load: loader() },
  ]);
  poll({ system: true, widgets: true });
  poll({ system: true, widgets: true });
  assert.deepEqual(started, [5000, 30000, 300000]);
  assert.deepEqual(stopped, []);

  poll({ system: true, widgets: false });
  assert.deepEqual(stopped, [2, 3]);
  poll();
  assert.deepEqual(stopped, [2, 3, 1]);
});

test("retiring a provider clears its snapshot and rejects late polls before re-enabling it", async (t) => {
  const original = globalThis.window;
  t.after(() => { globalThis.window = original; });
  globalThis.window = { setInterval: () => 1, clearInterval() {} };
  const slow = Promise.withResolvers();
  const responses = [Promise.resolve("alert"), slow.promise, Promise.resolve("current")];
  const applied = [];
  const load = createWidgetLoader(() => responses.shift(), (item) => applied.push(item));
  const poll = createWidgetPoller([{ feature: "truenas", intervalMs: 60000, load }]);
  poll({ truenas: true });
  await Promise.resolve();
  assert.deepEqual(applied, ["alert"]);

  const inFlight = load();
  poll({ truenas: false });
  slow.resolve("obsolete alert");
  await inFlight;
  assert.deepEqual(applied, ["alert", null]);

  poll({ truenas: true });
  await Promise.resolve();
  assert.deepEqual(applied, ["alert", null, "current"]);
});

test("a manual refresh enabling a provider already starts its first request", async (t) => {
  const original = globalThis.window;
  t.after(() => { globalThis.window = original; });
  globalThis.window = { setInterval: () => 1, clearInterval() {} };
  let requests = 0;
  const load = createWidgetLoader(async () => ++requests, () => {});
  const poll = createWidgetPoller([{ feature: "docker", intervalMs: 15000, load }]);
  const refresh = load();
  poll({ docker: true });
  await refresh;
  assert.equal(requests, 1);
});
