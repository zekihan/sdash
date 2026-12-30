import type { Dashboard, Service, ServiceHealth } from "../types";

type Health = Record<string, ServiceHealth>;

interface Requests {
  dashboard(): Promise<Dashboard>;
  health(): Promise<Health>;
}

export function createDashboardLoader(
  requests: Requests,
  applyDashboard: (data: Dashboard, widgetsChanged: boolean) => void,
  applyHealth: (data: Health) => void,
) {
  // A dashboard response carries two snapshots. A newer health event can
  // supersede the embedded probe results while the configuration is still useful.
  let sequence = 0;
  let lastDashboard = 0;
  let lastHealth = 0;
  let currentHealth: Health = {};
  let widgetConfig: string | undefined;

  function publishHealth(version: number, snapshot: Health) {
    if (version <= lastHealth) return;
    // An event queued before a newer HTTP response may arrive after it.
    // Only compare keys in the new full snapshot so removals still take effect.
    const next: Health = {};
    for (const [key, reading] of Object.entries(snapshot)) {
      const previous = currentHealth[key];
      next[key] = previous && Date.parse(previous.checkedAt) > Date.parse(reading.checkedAt)
        ? previous
        : reading;
    }
    lastHealth = version;
    currentHealth = next;
    applyHealth(next);
  }

  async function loadDashboard(reloadWidgets?: () => void) {
    const version = ++sequence;
    const data = await requests.dashboard();
    if (version <= lastDashboard) return null;
    lastDashboard = version;

    const health: Health = {};
    const widgets = [];
    for (const group of data.groups) {
      for (const service of group.services) {
        if (service.health) health[service.key] = service.health;
        if (service.widget) widgets.push([service.key, service.widget]);
      }
    }
    const config = JSON.stringify([data.features.widgets, widgets]);
    const widgetsChanged = widgetConfig !== undefined && config !== widgetConfig;
    applyDashboard(data, widgetsChanged);
    widgetConfig = config;
    publishHealth(version, health);
    if (widgetsChanged && data.features.widgets) reloadWidgets?.();
    return data;
  }

  async function loadHealth() {
    const version = ++sequence;
    publishHealth(version, await requests.health());
  }

  return {
    loadDashboard,
    loadHealth,
    receiveHealth: (snapshot: Health) => publishHealth(++sequence, snapshot),
  };
}

export function dashboardFilter(dashboard: Dashboard, filter: { group: string; downOnly: boolean }) {
  if ((filter.downOnly && !dashboard.features.health) ||
    (filter.group !== "all" && !dashboard.groups.some((group) => group.key === filter.group))) {
    return { group: "all", downOnly: false };
  }
  return filter;
}

export function dashboardServices(dashboard: Dashboard | null, health: Health) {
  const statuses: Health = {};
  const services: Service[] = (dashboard?.groups ?? []).flatMap((group) =>
    group.services.map((service) => {
      const status = health[service.key];
      if (status) statuses[service.key] = status;
      return { ...service, health: status };
    }),
  );
  return { services, statuses };
}
