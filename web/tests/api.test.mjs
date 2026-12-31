import assert from "node:assert/strict";
import test from "node:test";
import { ApiError, api, onUnauthorized, subscribeEvents } from "../src/lib/api.ts";

test("preference sync preserves the newer save when an older request is delayed", async (t) => {
  const olderPrefs = { theme: "light" };
  const newerPrefs = { theme: "dark" };
  const olderStarted = Promise.withResolvers();
  const releaseOlder = Promise.withResolvers();
  let stored;

  t.mock.method(globalThis, "fetch", async (path, request) => {
    assert.equal(path, "/api/preferences");
    assert.equal(request.method, "PUT");
    const prefs = JSON.parse(request.body);
    if (prefs.theme === olderPrefs.theme) {
      olderStarted.resolve();
      await releaseOlder.promise;
    }
    stored = prefs;
    return new Response();
  });

  const older = api.putPreferences(olderPrefs);
  await olderStarted.promise;
  const newer = api.putPreferences(newerPrefs);
  releaseOlder.resolve();
  await Promise.all([older, newer]);

  assert.deepEqual(stored, newerPrefs);
});

test("a failed preference save does not block a queued save", async (t) => {
  const fetch = t.mock.method(globalThis, "fetch", async (_, request) =>
    new Response(null, { status: JSON.parse(request.body).theme === "light" ? 500 : 200 }),
  );

  const older = api.putPreferences({ theme: "light" });
  const newer = api.putPreferences({ theme: "dark" });

  await Promise.all([assert.rejects(older, (error) => error instanceof ApiError && error.status === 500), newer]);
  assert.equal(fetch.mock.callCount(), 2);
});

test("opening and reconnecting the event stream recover missed configuration changes", (t) => {
  const original = globalThis.EventSource;
  t.after(() => { globalThis.EventSource = original; });
  let stream;
  globalThis.EventSource = class extends EventTarget {
    static CLOSED = 2;
    readyState = 0;
    constructor() {
      super();
      stream = this;
    }
    close() {
      this.closed = true;
    }
  };

  const events = [];
  const unsubscribe = subscribeEvents((event) => events.push(event.type));
  stream.dispatchEvent(new Event("open"));
  stream.dispatchEvent(new MessageEvent("health", { data: "{}" }));
  stream.dispatchEvent(new Event("error"));
  stream.dispatchEvent(new Event("open"));
  stream.dispatchEvent(new Event("config"));
  stream.readyState = EventSource.CLOSED;
  stream.dispatchEvent(new Event("error"));
  unsubscribe();

  assert.deepEqual(events, ["config", "health", "config", "config", "config"]);
  assert.equal(stream.closed, true);
});

test("expired sessions surface even if callers retain a previous snapshot", async (t) => {
  let expired = 0;
  const unsubscribe = onUnauthorized(() => expired++);
  t.after(unsubscribe);

  let status = 503;
  t.mock.method(globalThis, "fetch", async () => Response.json({}, { status }));
  await assert.rejects(api.system(), ApiError);
  assert.equal(expired, 0);

  status = 401;
  await assert.rejects(api.system(), ApiError);
  await assert.rejects(api.getPreferences(), ApiError);
  await assert.rejects(api.putPreferences({}), ApiError);
  await assert.rejects(api.action("/api/actions/example", {}), ApiError);
  assert.equal(expired, 4);

  unsubscribe();
  await assert.rejects(api.dashboard(), ApiError);
  assert.equal(expired, 4);
});
