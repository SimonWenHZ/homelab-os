/**
 * Canonical URL router for HomeLab Console.
 * Every module and sub-tab is reflected in the URL pathname + search params and pushed
 * to browser history so Back/Forward and direct links work consistently across all pages.
 */

import { useCallback, useEffect, useRef, useState } from "react";
import { safeLocalGet, safeLocalSet, safeSessionGet, safeSessionSet } from "../lib/storage";
import type { V5Module } from "../components/v5/UniFiShell";
import type { TopologySubTab } from "../components/v5/TopologyV5";
import type { ClientsSubTab } from "../components/v5/ClientsV5";
import type { HardwareSubTab } from "../components/v5/HardwareRadioV5";
import type { ProxySubTab } from "../components/v5/ProxyV5";
import type { PolicySubTab } from "../components/v5/PolicyV5";
import type { SpeedMode } from "../components/v5/SpeedV5";
import type { SettingKey } from "../features/settings/SettingsNavConfig";
import type { DriveSection } from "../features/drive/DriveView";

export interface AppRoute {
  module: V5Module;
  tab: string;
  clientId: string | null;
  /** The device a policy or timeline page is about. */
  policyMac: string;
}

const VALID_MODULES: readonly V5Module[] = [
  "overview",
  "topology",
  "clients",
  "hardware",
  "timeline",
  "proxy",
  "policy",
  "console",
  "speed",
  "docker",
  "drive",
  "settings",
];

const DEFAULT_TABS: Record<V5Module, string> = {
  overview: "dashboard",
  topology: "flow",
  clients: "list",
  hardware: "ports",
  timeline: "main",
  proxy: "overview",
  policy: "zones",
  console: "main",
  speed: "wan",
  docker: "main",
  drive: "usage",
  settings: "main",
};

const VALID_TABS: Record<V5Module, readonly string[]> = {
  overview: ["dashboard"],
  topology: ["flow", "floorplan"] satisfies readonly TopologySubTab[],
  clients: ["list", "bluetooth"] satisfies readonly ClientsSubTab[],
  hardware: ["ports", "radio"] satisfies readonly HardwareSubTab[],
  timeline: ["main"],
  proxy: ["overview", "policy", "flows"] satisfies readonly ProxySubTab[],
  policy: ["zones", "unified", "device"] satisfies readonly PolicySubTab[],
  console: ["main"],
  speed: ["wan", "lan", "proxy"] satisfies readonly SpeedMode[],
  docker: ["main"],
  drive: ["usage", "files", "wake", "smart", "samba"] satisfies readonly DriveSection[],
  // "main" is the index on phones and the first section on desktop.
  settings: ["main", "firewall", "wan", "lan", "dns", "portforward", "ddns", "sqm", "crontab", "system"] satisfies readonly ("main" | SettingKey)[],
};

const ROUTE_STORAGE_KEY = "hl-route-v6";

export function normalizeTab(mod: V5Module, rawTab?: string | null): string {
  const allowed = VALID_TABS[mod];
  if (rawTab && allowed.includes(rawTab)) return rawTab;
  return DEFAULT_TABS[mod];
}

export function parseRouteFromUrl(pathname: string, search: string, hash: string): AppRoute | null {
  const params = new URLSearchParams(search);
  const clientId = params.get("client") || null;
  const policyMac = (params.get("mac") || "").toUpperCase();
  const rawTab = params.get("tab") || params.get("mode");

  if (clientId) {
    return { module: "clients", tab: "list", clientId, policyMac: "" };
  }

  // Primary clean pathname: /overview, /clients, /hardware, /proxy, etc.
  const seg = pathname.replace(/^\/+|\/+$/g, "").split("/")[0]?.toLowerCase() ?? "";
  if (VALID_MODULES.includes(seg as V5Module)) {
    const mod = seg as V5Module;
    // The connection log used to be a tab of the clients page.
    if (mod === "clients" && rawTab === "events") {
      return { module: "timeline", tab: DEFAULT_TABS.timeline, clientId: null, policyMac };
    }
    return { module: mod, tab: normalizeTab(mod, rawTab), clientId: null, policyMac };
  }

  // Legacy hash shortcuts (#speed, #proxy, #/hardware, #policy, #console, #network)
  const hashSeg = hash.replace(/^#\/?/, "").toLowerCase();
  if (hashSeg) {
    const mapped: V5Module | null =
      hashSeg === "network"
        ? "overview"
        : VALID_MODULES.includes(hashSeg as V5Module)
          ? (hashSeg as V5Module)
          : null;
    if (mapped) {
      return { module: mapped, tab: normalizeTab(mapped, rawTab), clientId: null, policyMac };
    }
  }

  return null;
}

export function buildRouteUrl(route: AppRoute): string {
  const params = new URLSearchParams();
  if (route.tab && route.tab !== DEFAULT_TABS[route.module]) {
    params.set(route.module === "speed" ? "mode" : "tab", route.tab);
  }
  if (route.module === "clients" && route.clientId) {
    params.set("client", route.clientId);
  }
  if ((route.module === "policy" || route.module === "timeline") && route.policyMac) {
    params.set("mac", route.policyMac);
  }
  const qs = params.toString();
  const basePath = route.module === "overview" && !qs ? "/" : `/${route.module}`;
  return qs ? `${basePath}?${qs}` : basePath;
}

function readSavedRoute(): AppRoute {
  const raw = safeLocalGet(ROUTE_STORAGE_KEY);
  if (raw) {
    try {
      const obj = JSON.parse(raw) as Partial<AppRoute>;
      if (obj.module && VALID_MODULES.includes(obj.module)) {
        return {
          module: obj.module,
          tab: normalizeTab(obj.module, obj.tab),
          clientId: null,
          policyMac: "",
        };
      }
    } catch (err) {
      console.warn("[router] invalid saved route JSON:", err);
    }
  }
  return { module: "overview", tab: DEFAULT_TABS.overview, clientId: null, policyMac: "" };
}

function saveRoute(route: AppRoute): void {
  safeLocalSet(ROUTE_STORAGE_KEY, JSON.stringify({ module: route.module, tab: route.tab }));
}

export function resolveInitialRoute(): AppRoute {
  if (typeof window === "undefined") {
    return { module: "overview", tab: DEFAULT_TABS.overview, clientId: null, policyMac: "" };
  }
  const fromUrl = parseRouteFromUrl(window.location.pathname, window.location.search, window.location.hash);
  return fromUrl ?? readSavedRoute();
}

/** What a reload keeps from its history entry: where it was opened from, and the drive folder on the files page. */
export function stateAfterReload(state: unknown, route: AppRoute) {
  const old = (state && typeof state === "object" ? state : {}) as {
    hlFrom?: string;
    hlDrive?: { root?: string; path?: string };
  };
  const drive = route.module === "drive" && route.tab === "files" ? old.hlDrive : undefined;
  return {
    hlRoute: route,
    ...(old.hlFrom ? { hlFrom: old.hlFrom } : {}),
    ...(drive?.root ? { hlDriveTab: "files", hlDrive: { root: drive.root, path: drive.path || "/" } } : {}),
  };
}

export function routesEqual(a: AppRoute, b: AppRoute): boolean {
  return (
    a.module === b.module &&
    a.tab === b.tab &&
    a.clientId === b.clientId &&
    a.policyMac === b.policyMac
  );
}

export function useRouter() {
  const [route, setRoute] = useState<AppRoute>(() => resolveInitialRoute());
  const routeRef = useRef<AppRoute>(route);
  routeRef.current = route;
  const depthRef = useRef(0);

  // Anchor initial history entry and listen to browser Back/Forward
  useEffect(() => {
    if (typeof window === "undefined") return;
    const initial = routeRef.current;
    saveRoute(initial);
    try {
      window.history.replaceState(stateAfterReload(window.history.state, initial), "", buildRouteUrl(initial));
    } catch (err) {
      console.warn("[router] history.replaceState unavailable:", err);
    }

    const onPop = (e: PopStateEvent) => {
      const stateRoute =
        e.state && typeof e.state === "object" && (e.state as { hlRoute?: AppRoute }).hlRoute
          ? (e.state as { hlRoute: AppRoute }).hlRoute
          : parseRouteFromUrl(window.location.pathname, window.location.search, window.location.hash) ?? {
              module: "overview" as V5Module,
              tab: DEFAULT_TABS.overview,
              clientId: null,
              policyMac: "",
            };
      if (VALID_MODULES.includes(stateRoute.module)) {
        const normalized: AppRoute = {
          module: stateRoute.module,
          tab: normalizeTab(stateRoute.module, stateRoute.tab),
          clientId: stateRoute.clientId || null,
          policyMac: stateRoute.policyMac || "",
        };
        routeRef.current = normalized;
        saveRoute(normalized);
        setRoute(normalized);
      }
    };
    window.addEventListener("popstate", onPop);
    return () => window.removeEventListener("popstate", onPop);
  }, []);

  // Per-route scroll restoration (resets dock baseline cleanly)
  const routeKey = route.clientId
    ? `client:${route.clientId}`
    : `${route.module}:${route.tab}`;

  useEffect(() => {
    if (typeof window === "undefined") return;
    const savedY = Number(safeSessionGet(`hl-scroll:${routeKey}`));
    const restoreFrame = window.requestAnimationFrame(() => {
      window.scrollTo({ top: Number.isFinite(savedY) ? Math.max(0, savedY) : 0, behavior: "instant" });
      window.dispatchEvent(new Event("homelab:scroll-restored"));
    });
    let raf = 0;
    const onScroll = () => {
      if (raf) return;
      raf = window.requestAnimationFrame(() => {
        raf = 0;
        safeSessionSet(`hl-scroll:${routeKey}`, String(Math.round(window.scrollY)));
      });
    };
    window.addEventListener("scroll", onScroll, { passive: true });
    return () => {
      window.cancelAnimationFrame(restoreFrame);
      window.removeEventListener("scroll", onScroll);
      if (raf) window.cancelAnimationFrame(raf);
    };
  }, [routeKey]);

  const navigate = useCallback(
    (
      next: Partial<AppRoute> & { module?: V5Module },
      opts: { replace?: boolean } = {},
    ) => {
      const prev = routeRef.current;
      const mod = next.module ?? prev.module;
      const tab =
        next.tab !== undefined
          ? normalizeTab(mod, next.tab)
          : mod === prev.module
            ? prev.tab
            : DEFAULT_TABS[mod];
      const target: AppRoute = {
        module: mod,
        tab,
        clientId: next.clientId !== undefined ? next.clientId : mod === "clients" && next.module === undefined ? prev.clientId : null,
        policyMac: next.policyMac !== undefined ? next.policyMac.toUpperCase() : mod === "policy" ? prev.policyMac : "",
      };
      if (routesEqual(prev, target)) return;

      routeRef.current = target;
      saveRoute(target);
      setRoute(target);

      if (typeof window !== "undefined") {
        try {
          const href = buildRouteUrl(target);
          if (opts.replace) {
            window.history.replaceState({ hlRoute: target }, "", href);
          } else {
            depthRef.current += 1;
            window.history.pushState({ hlRoute: target, hlFrom: `${prev.module}:${prev.tab}` }, "", href);
          }
        } catch (err) {
          console.warn("[router] history update unavailable:", err);
        }
      }
    },
    [],
  );

  const selectModule = useCallback(
    (mod: V5Module, tab?: string) => {
      navigate({ module: mod, tab: tab ?? DEFAULT_TABS[mod], clientId: null });
    },
    [navigate],
  );

  const selectTab = useCallback(
    (tab: string) => {
      navigate({ tab, clientId: null });
    },
    [navigate],
  );

  const openClient = useCallback(
    (clientId: string) => {
      navigate({ module: "clients", tab: "list", clientId });
    },
    [navigate],
  );

  const closeClient = useCallback(() => {
    if (depthRef.current > 0 && typeof window !== "undefined") {
      depthRef.current -= 1;
      window.history.back();
      return;
    }
    navigate({ module: "clients", tab: "list", clientId: null }, { replace: true });
  }, [navigate]);

  /** Back to the phone index: step back when we came from it, so the browser's Back does not reopen the section. */
  const closeSettingsSection = useCallback(() => {
    if ((window.history.state as { hlFrom?: string } | null)?.hlFrom === "settings:main") {
      window.history.back();
      return;
    }
    navigate({ module: "settings", tab: "main" }, { replace: true });
  }, [navigate]);

  const openDevicePolicy = useCallback(
    (mac: string) => {
      navigate({ module: "policy", tab: "device", policyMac: mac.toUpperCase(), clientId: null });
    },
    [navigate],
  );

  const openTimeline = useCallback(
    (mac = "") => {
      navigate({ module: "timeline", policyMac: mac, clientId: null });
    },
    [navigate],
  );

  return {
    route,
    routeKey,
    navigate,
    selectModule,
    selectTab,
    openClient,
    closeClient,
    closeSettingsSection,
    openDevicePolicy,
    openTimeline,
  };
}
