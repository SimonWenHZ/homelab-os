import type { NetControllerInfo, NetworkSnapshot } from "../types/network.ts";

/** Short label for the gateway in topology views: host name first, then the model's first word. */
export function routerShortName(snap: NetworkSnapshot): string {
  const host = (snap.router.hostName || "").trim();
  if (host) return host;
  const model = (snap.router.model || "").trim();
  if (model) return model.split(/\s+/)[0];
  return "Router";
}

/** Formats the wired NIC array exactly as the kernel enumerates it. */
export function netArrayText(cards: NetControllerInfo[] | undefined): string {
  if (!cards || cards.length === 0) return "—";
  return cards.map((c) => `${c.vendor} ${c.chip} × ${c.count}`).join(" / ");
}
