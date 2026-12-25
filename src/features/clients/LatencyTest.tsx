import { tr } from "../../i18n/index.ts";
import { useEffect, useState } from "react";
import type { ClientDevice, NetworkSnapshot } from "../../types/network";
import { runLivePing } from "../../engine/liveAdapter";
import { routerShortName } from "../../engine/routerIdentity.ts";
import { useDeferPageUpdate } from "../../engine/pageUpdate.ts";
import { HardwareGlyph } from "../../components/HardwareGlyph";
import { IspCarrierLogo } from "../../components/IspCarrierLogo";
import { CenteredModal, ModalHeader } from "../../components/v5/UniFiPrimitives";
import { summarizeLatency } from "./latencyStats";

const TOTAL = 20;
const GIVE_UP_AFTER = 5;
const PAUSE_MS = 150;
const W = 400;
const H = 112;

/** Router to carrier latency, 0 when unknown. Some carrier gateways never answer; the way to the internet stands in then. */
export function carrierHopMs(snap: NetworkSnapshot): number {
  const { carrierHopMs: hop, wan1LatencyMs: internet } = snap.router ?? {};
  return [hop, internet].find((v): v is number => typeof v === "number" && v > 0) ?? 0;
}

export const fmtHop = (ms: number) => (ms < 1 ? "<1 ms" : `${ms < 10 ? ms.toFixed(1) : Math.round(ms)} ms`);

function Hop({ label, dashed }: { label: string; dashed?: boolean }) {
  return (
    <div className="flex min-w-0 flex-1 flex-col items-center gap-1.5 pt-1">
      <span className="u5-mono whitespace-nowrap text-[length:var(--u5-fs-sm)] text-[var(--u5-ink)]">{label}</span>
      <span className={`w-full border-t-[1.5px] border-[var(--u5-blue)] ${dashed ? "border-dotted" : ""}`} />
    </div>
  );
}

function HopNode({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="flex w-[84px] shrink-0 flex-col items-center gap-1.5">
      <div className="flex h-10 items-center justify-center">{children}</div>
      <span className="w-full truncate text-center text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-2)]">{label}</span>
    </div>
  );
}

function LatencyChart({ samples, maxMs }: { samples: number[]; maxMs: number }) {
  const top = Math.max(4, Math.ceil((maxMs * 1.25) / 4) * 4);
  const px = (i: number) => (i / (TOTAL - 1)) * W;
  const py = (ms: number) => H - (ms / top) * H;
  // A lost packet leaves a gap, never a made-up value.
  const runs: number[][] = [];
  samples.forEach((ms, i) => {
    if (ms < 0) return;
    if (i > 0 && samples[i - 1] >= 0) runs[runs.length - 1].push(i);
    else runs.push([i]);
  });
  return (
    <div className="flex gap-2">
      <div className="u5-mono -my-[5px] flex h-[122px] w-7 shrink-0 flex-col justify-between text-right text-[length:var(--u5-fs-xs)] leading-none text-[var(--u5-ink-3)]">
        {[4, 3, 2, 1, 0].map((n) => <span key={n}>{(top / 4) * n}</span>)}
      </div>
      <div className="min-w-0 flex-1">
        <svg viewBox={`0 0 ${W} ${H}`} preserveAspectRatio="none" className="block h-[112px] w-full" aria-hidden="true">
          {[0, 1, 2, 3, 4].map((n) => (
            <g key={n} stroke="var(--u5-border)" strokeWidth="1">
              <line x1="0" x2={W} y1={(n / 4) * H} y2={(n / 4) * H} vectorEffect="non-scaling-stroke" />
              <line x1={(n / 4) * W} x2={(n / 4) * W} y1="0" y2={H} vectorEffect="non-scaling-stroke" />
            </g>
          ))}
          {runs.map((run) => {
            const right = run.length > 1 ? px(run[run.length - 1]) : Math.min(W, px(run[0]) + 3);
            const line = run.map((i) => `L${px(i).toFixed(1)},${py(samples[i]).toFixed(1)}`).join(" ");
            const end = run.length > 1 ? "" : ` L${right.toFixed(1)},${py(samples[run[0]]).toFixed(1)}`;
            return (
              <path key={run[0]} d={`M${px(run[0]).toFixed(1)},${H} ${line}${end} L${right.toFixed(1)},${H} Z`} fill="var(--u5-ok)" fillOpacity="0.38" />
            );
          })}
        </svg>
        <div className="u5-mono mt-1.5 flex justify-between text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)]">
          <span>1</span>
          <span>{TOTAL / 2}</span>
          <span>{TOTAL}</span>
        </div>
      </div>
    </div>
  );
}

function LatencyDialog({ client, snap, onClose }: { client: ClientDevice; snap: NetworkSnapshot; onClose: () => void }) {
  const [round, setRound] = useState(0);
  const [samples, setSamples] = useState<number[]>([]);
  const [running, setRunning] = useState(true);
  const [failed, setFailed] = useState(false);
  useDeferPageUpdate(running);

  useEffect(() => {
    const ctrl = new AbortController();
    const run = async () => {
      setSamples([]);
      setFailed(false);
      setRunning(true);
      const got: number[] = [];
      while (got.length < TOTAL) {
        const res = await runLivePing(client.ip, 1, ctrl.signal);
        if (ctrl.signal.aborted) return;
        if (!res?.ok || !res.samples?.length) {
          setFailed(true);
          break;
        }
        got.push(res.samples[0]);
        setSamples([...got]);
        if (got.length === GIVE_UP_AFTER && got.every((ms) => ms < 0)) break;
        await new Promise((resolve) => window.setTimeout(resolve, PAUSE_MS));
        if (ctrl.signal.aborted) return;
      }
      setRunning(false);
    };
    void run();
    return () => ctrl.abort();
  }, [client.ip, round]);

  const { received, lossPct, min, avg, max } = summarizeLatency(samples);
  const wan = carrierHopMs(snap);
  const deviceHop = received > 0 ? fmtHop(avg) : running ? "…" : tr("无响应");

  return (
    <CenteredModal open onClose={onClose} maxWidth={500} ariaLabel={tr("延迟测试")}>
      <ModalHeader title={tr("延迟测试")} onClose={onClose} />
      <div className="flex flex-col gap-5 px-5 pb-5">
        <div className="flex items-start">
          <HopNode label={snap.router.ispDisplay || snap.router.ispName || tr("外网")}>
            <IspCarrierLogo carrierId={snap.router.ispCarrierId} size={30} />
          </HopNode>
          <Hop label={wan > 0 ? fmtHop(wan) : "—"} />
          <HopNode label={routerShortName(snap)}>
            <HardwareGlyph kind="gateway" ports={snap.ports} chassis={snap.router.chassis} size="sm" />
          </HopNode>
          <Hop label={deviceHop} dashed={client.band !== "wired"} />
          <HopNode label={client.alias || client.name}>
            <HardwareGlyph kind={client.kind} size="sm" />
          </HopNode>
        </div>

        <div className="flex flex-col gap-3 rounded-[var(--u5-r-panel)] bg-[var(--u5-subtle)] p-4 text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-2)]" aria-live="polite">
          <div className={failed ? "text-[var(--u5-bad)]" : undefined}>
            {failed ? tr("测试中断，网关没有返回结果") : tr("已发 {0} / 收到 {1} / 丢包 {2}%", samples.length, received, lossPct.toFixed(1))}
          </div>
          <div className="flex flex-wrap gap-x-6 gap-y-1">
            {([[tr("最低"), min], [tr("平均"), avg], [tr("最高"), max]] as const).map(([label, ms]) => (
              <span key={label}>
                <span className="font-semibold text-[var(--u5-ink)]">{label}</span>{" "}
                <span className="u5-mono">{received > 0 ? `${ms.toFixed(1)} ms` : "—"}</span>
              </span>
            ))}
          </div>
          <div className="u5-mono flex h-[60px] flex-col gap-1">
            {samples.map((ms, i) => ({ ms, seq: i + 1 })).slice(-3).reverse().map(({ ms, seq }) => (
              <span key={seq} className={ms < 0 ? "text-[var(--u5-bad)]" : undefined}>
                {seq}. {client.ip} {ms < 0 ? tr("超时") : `${ms.toFixed(1)} ms`}
              </span>
            ))}
          </div>
        </div>

        <div className="flex flex-col gap-2.5">
          <span className="text-[length:var(--u5-fs-base)] font-semibold text-[var(--u5-ink)]">{tr("延迟 (ms)")}</span>
          <LatencyChart samples={samples} maxMs={max} />
        </div>

        <div className="flex justify-end gap-2">
          <button type="button" className="u5-btn u5-btn-secondary" onClick={onClose}>{tr("关闭")}</button>
          <button type="button" className="u5-btn u5-btn-primary" disabled={running} onClick={() => setRound((n) => n + 1)}>
            {running ? tr("测试中…") : tr("重新测试")}
          </button>
        </div>
      </div>
    </CenteredModal>
  );
}

/** Pings the device from the gateway and shows each reply as it arrives. */
export function LatencyTestButton({ client, snap, className, children }: { client: ClientDevice; snap: NetworkSnapshot; className: string; children: React.ReactNode }) {
  const [open, setOpen] = useState(false);
  if (!client.ip) return null;
  return (
    <>
      <button type="button" disabled={!client.online} onClick={() => setOpen(true)} className={className}>{children}</button>
      {open && <LatencyDialog client={client} snap={snap} onClose={() => setOpen(false)} />}
    </>
  );
}
