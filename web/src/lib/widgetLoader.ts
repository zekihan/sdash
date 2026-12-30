import type { Dashboard } from "../types";

interface WidgetSource {
  feature: keyof Dashboard["features"];
  intervalMs: number;
  load: () => Promise<void>;
}

/** Repeated stream reconnects must not postpone longer polling intervals. */
export function createWidgetPoller(sources: readonly WidgetSource[]) {
  const timers = new Map<WidgetSource, number>();
  return (features?: Dashboard["features"]) => {
    for (const source of sources) {
      const timer = timers.get(source);
      if (features?.[source.feature]) {
        if (timer === undefined) {
          timers.set(source, window.setInterval(() => void source.load(), source.intervalMs));
        }
      } else if (timer !== undefined) {
        window.clearInterval(timer);
        timers.delete(source);
      }
    }
  };
}

export function createWidgetLoader<T>(request: () => Promise<T>, apply: (data: T) => void) {
  let latestRequest = 0;
  let latestApplied = 0;

  async function load() {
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

  load.invalidate = () => {
    latestApplied = latestRequest;
  };
  return load;
}
