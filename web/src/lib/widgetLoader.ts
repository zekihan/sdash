import type { Dashboard } from "../types";

interface WidgetSource {
  feature: keyof Dashboard["features"];
  intervalMs: number;
  load: ReturnType<typeof createWidgetLoader>;
}

/** Repeated stream reconnects must not postpone longer polling intervals. */
export function createWidgetPoller(sources: readonly WidgetSource[]) {
  const timers = new Map<WidgetSource, number>();
  return (features?: Dashboard["features"]) => {
    for (const source of sources) {
      const timer = timers.get(source);
      if (features?.[source.feature]) {
        if (timer === undefined) {
          source.load.initialize();
          timers.set(source, window.setInterval(() => void source.load(), source.intervalMs));
        }
      } else if (timer !== undefined) {
        window.clearInterval(timer);
        timers.delete(source);
        if (features) source.load.invalidate();
      }
    }
  };
}

export function createWidgetLoader<T>(request: () => Promise<T>, apply: (data: T | null) => void) {
  let latestRequest = 0;
  let latestApplied = 0;
  let requested = false;

  async function load() {
    requested = true;
    const sequence = ++latestRequest;
    try {
      const data = await request();
      if (sequence > latestApplied) {
        latestApplied = sequence;
        apply(data);
      }
    } catch {
      // Preserve the last successful snapshot on request failure.
    }
  }

  // A manual refresh can already have fetched a newly enabled source.
  load.initialize = () => {
    if (!requested) void load();
  };
  load.invalidate = () => {
    requested = false;
    latestApplied = latestRequest;
    apply(null);
  };
  return load;
}
