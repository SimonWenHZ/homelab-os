import type { EthernetPort } from "../types/network.ts";

/**
 * A single-uplink gateway only ever shows one WAN, so the agent's physical
 * `WAN1` role is presented as plain `WAN`. Everything else renders as-is.
 * Keep this at the display layer: comparisons, defaults and types stay `WAN1`.
 */
export function portRoleLabel(role: EthernetPort["role"]): string {
  return role === "WAN1" ? "WAN" : role;
}
