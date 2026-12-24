import { useEffect, useState } from "react";
import type { StorageDrive } from "../../types/network";
import { getJSON } from "../../components/tools/toolsApi";

/** Vendor health percentage per S.M.A.R.T. disk key (the kernel basename, e.g. "sda"). */
export type SmartHealthMap = Record<string, number>;

const REFRESH_MS = 5 * 60 * 1000;

/**
 * Reads the vendor health percentage of each drive once, so the bay cards can show
 * "SMART 86%" before anyone opens the S.M.A.R.T. panel. Requests run one disk at a time
 * (one smartctl process on the router) and repeat every five minutes; failures are silent.
 */
export function useDriveSmartHealth(drives: StorageDrive[]): SmartHealthMap {
  const [health, setHealth] = useState<SmartHealthMap>({});
  const [tick, setTick] = useState(0);
  const keys = drives
    .map((d) => (d.smartKey || "").trim())
    .filter(Boolean)
    .filter((k, i, arr) => arr.indexOf(k) === i)
    .join(",");

  useEffect(() => {
    const timer = window.setInterval(() => setTick((v) => v + 1), REFRESH_MS);
    return () => window.clearInterval(timer);
  }, []);

  useEffect(() => {
    if (!keys) return;
    const ctrl = new AbortController();
    let alive = true;
    void (async () => {
      for (const key of keys.split(",")) {
        try {
          const rep = await getJSON<{ healthPct?: number }>(
            `/api/v1/tools/storage/smart?disk=${encodeURIComponent(key)}`,
            ctrl.signal,
          );
          if (!alive) return;
          const pct = rep?.healthPct;
          if (typeof pct === "number" && pct >= 0) {
            setHealth((prev) => (prev[key] === pct ? prev : { ...prev, [key]: pct }));
          }
        } catch (err) {
          // One unreadable disk must not stop the rest of the loop.
          if (ctrl.signal.aborted) return;
          void err;
          continue;
        }
      }
    })();
    return () => {
      alive = false;
      ctrl.abort();
    };
  }, [keys, tick]);

  return health;
}

/** Telemetry health first, then the value read on demand from the S.M.A.R.T. endpoint. */
export function driveHealthPct(d: StorageDrive, map?: SmartHealthMap): number | undefined {
  if (typeof d.healthPct === "number" && d.healthPct >= 0) return d.healthPct;
  const key = (d.smartKey || "").trim();
  if (key && map && typeof map[key] === "number") return map[key];
  return undefined;
}
