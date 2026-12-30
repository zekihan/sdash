import type {
  ArrLookupResult,
  CalendarData,
  Dashboard,
  DockerInfo,
  Argus,
  CrowdSec,
  MediaRailData,
  Kubernetes,
  Me,
  Pbs,
  Proxmox,
  TrueNAS,
  ServiceHealth,
  ServiceWidget,
  SystemInfo,
  Weather,
} from "../types";

export class ApiError extends Error {
  status: number;
  constructor(status: number, message: string) {
    super(message);
    this.status = status;
  }
}

const sessionEvents = new EventTarget();

export function onUnauthorized(listener: () => void): () => void {
  sessionEvents.addEventListener("unauthorized", listener);
  return () => sessionEvents.removeEventListener("unauthorized", listener);
}

async function request(path: string, options: RequestInit) {
  const res = await fetch(path, options);
  if (res.status === 401) sessionEvents.dispatchEvent(new Event("unauthorized"));
  return res;
}

async function getJSON<T>(path: string): Promise<T> {
  const res = await request(path, { headers: { Accept: "application/json" } });
  if (!res.ok) {
    throw new ApiError(res.status, `${path} failed with ${res.status}`);
  }
  return (await res.json()) as T;
}

let preferenceWrites = Promise.resolve();

export const api = {
  me: () => getJSON<Me>("/api/me"),
  dashboard: () => getJSON<Dashboard>("/api/dashboard"),
  health: () => getJSON<Record<string, ServiceHealth>>("/api/health/services"),
  system: () => getJSON<SystemInfo>("/api/system"),
  docker: () => getJSON<DockerInfo>("/api/docker"),
  weather: () => getJSON<Weather>("/api/weather"),
  kubernetes: () => getJSON<Kubernetes>("/api/kubernetes"),
  proxmox: () => getJSON<Proxmox>("/api/proxmox"),
  pbs: () => getJSON<Pbs>("/api/pbs"),
  truenas: () => getJSON<TrueNAS>("/api/truenas"),
  crowdsec: () => getJSON<CrowdSec>("/api/crowdsec"),
  calendar: () => getJSON<CalendarData>("/api/calendar"),
  mediaRail: () => getJSON<MediaRailData>("/api/media-rail"),
  arrLookup: (type: string, term: string) =>
    getJSON<ArrLookupResult[]>(`/api/arr/lookup?type=${encodeURIComponent(type)}&term=${encodeURIComponent(term)}`),
  getPreferences: () => getJSON<{ enabled: boolean; prefs: unknown }>("/api/preferences"),
  putPreferences: async (prefs: unknown) => {
    const body = JSON.stringify(prefs);
    // Overlapping writes can reach the server out of order.
    const write = preferenceWrites.then(async () => {
      const res = await request("/api/preferences", {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body,
      });
      if (!res.ok) throw new ApiError(res.status, "preference sync failed");
    });
    preferenceWrites = write.catch(() => undefined);
    return write;
  },
  action: async (path: string, body: unknown) => {
    const res = await request(path, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    });
    if (!res.ok) {
      let message = `action failed with ${res.status}`;
      try {
        const parsed = (await res.json()) as { error?: string };
        if (parsed.error) message = parsed.error;
      } catch {
        // keep the generic message
      }
      throw new ApiError(res.status, message);
    }
  },
  argus: () => getJSON<Argus>("/api/gatus"),
  serviceWidgets: () => getJSON<Record<string, ServiceWidget>>("/api/service-widgets"),
  logout: async () => {
    await fetch("/api/logout", { method: "POST" });
  },
};

export type LiveEvent =
  | { type: "health"; data: Record<string, ServiceHealth> }
  | { type: "config"; data: unknown };

/** Subscribe to the server-sent event stream. Returns an unsubscribe fn. */
export function subscribeEvents(onEvent: (event: LiveEvent) => void): () => void {
  const source = new EventSource("/api/events");

  source.addEventListener("health", (raw) => {
    try {
      onEvent({ type: "health", data: JSON.parse((raw as MessageEvent).data) });
    } catch {
      // malformed frame: next round resyncs
    }
  });
  // Config notifications are not replayed. Also close the gap between
  // loading the initial dashboard and subscribing to the stream.
  const resync = () => onEvent({ type: "config", data: null });
  source.addEventListener("open", resync);
  source.addEventListener("config", resync);
  source.addEventListener("error", () => {
    // EventSource hides the HTTP status. A normal dashboard request can
    // distinguish an expired session from an interrupted connection.
    if (source.readyState === EventSource.CLOSED) resync();
  });

  return () => source.close();
}
