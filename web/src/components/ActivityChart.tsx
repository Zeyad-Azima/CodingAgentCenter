import { useMemo, useRef, useState } from "react";
import { bytes } from "../format";

interface Point { day: string; snapshots: number; bytes: number }

/** Single-series bar chart: snapshots stored per day. */
export function ActivityChart({ data, height = 168 }: { data: Point[]; height?: number }) {
  const [hover, setHover] = useState<number | null>(null);
  const wrap = useRef<HTMLDivElement>(null);
  const W = 640, H = height, padB = 22, padT = 8;
  const max = Math.max(1, ...data.map((d) => d.snapshots));
  const ticks = useMemo(() => {
    const raw = max / 3;
    const p = 10 ** Math.floor(Math.log10(raw));
    const n = raw / p;
    const step = Math.max(1, (n <= 1 ? 1 : n <= 2 ? 2 : n <= 5 ? 5 : 10) * p);
    const out: number[] = [];
    for (let v = 0; v <= max; v += step) out.push(v);
    if (out[out.length - 1] < max) out.push(out[out.length - 1] + step);
    return out;
  }, [max]);
  const top = ticks[ticks.length - 1] || 1;
  // room for the widest y-axis label (≈6.6px per digit at 11px) plus the 8px gap
  const padL = Math.ceil(String(top).length * 6.6) + 12;
  const plotW = W - padL, plotH = H - padB - padT;
  const slot = plotW / data.length;
  const bw = Math.max(4, Math.min(28, slot - 6));
  const y = (v: number) => padT + plotH - (v / top) * plotH;

  const label = (d: string) => new Date(d + "T00:00:00").toLocaleDateString(undefined, { month: "short", day: "numeric" });

  return (
    <div className="chart" ref={wrap} onMouseLeave={() => setHover(null)}>
      <svg viewBox={`0 0 ${W} ${H}`} role="img" aria-label="Snapshots stored per day, last 14 days">
        <g className="grid">
          {ticks.map((t) => <line key={t} x1={padL} x2={W} y1={y(t)} y2={y(t)} strokeWidth={1} />)}
        </g>
        <g className="axis">
          {ticks.map((t) => <text key={t} x={padL - 8} y={y(t) + 3.5} textAnchor="end">{t}</text>)}
          {data.map((d, i) => (i % 2 === (data.length - 1) % 2 ? (
            <text key={d.day} x={padL + slot * i + slot / 2} y={H - 4} textAnchor="middle">{i === data.length - 1 ? "Today" : label(d.day)}</text>
          ) : null))}
        </g>
        <g className="bars">
          {data.map((d, i) => {
            const x = padL + slot * i + (slot - bw) / 2;
            const h = d.snapshots ? Math.max(3, (d.snapshots / top) * plotH) : 0;
            const yy = padT + plotH - h;
            const r = Math.min(4, bw / 2, h);
            return (
              <g key={d.day}>
                <rect className="hit" x={padL + slot * i} y={padT} width={slot} height={plotH} onMouseEnter={() => setHover(i)} />
                {h > 0 && (
                  <path className={`bar${hover === i ? " on" : ""}${i === data.length - 1 ? " today" : ""}`}
                    d={`M${x},${yy + h} V${yy + r} Q${x},${yy} ${x + r},${yy} H${x + bw - r} Q${x + bw},${yy} ${x + bw},${yy + r} V${yy + h} Z`}>
                    <animate attributeName="opacity" from="0" to="1" dur="0.5s" begin={`${i * 0.03}s`} fill="freeze" />
                  </path>
                )}
              </g>
            );
          })}
        </g>
        <line x1={padL} x2={W} y1={padT + plotH} y2={padT + plotH} stroke="var(--line-2)" strokeWidth={1} />
      </svg>
      {hover !== null && wrap.current && (() => {
        const d = data[hover];
        const rect = wrap.current.getBoundingClientRect();
        const sx = rect.width / W;
        const h = (d.snapshots / top) * plotH;
        return (
          <div className="tip" style={{ left: (padL + slot * hover + slot / 2) * sx, top: (padT + plotH - h) * (rect.height / H) }}>
            <b>{d.snapshots}</b> snapshot{d.snapshots === 1 ? "" : "s"} <span className="m">· {bytes(d.bytes)} · {label(d.day)}</span>
          </div>
        );
      })()}
    </div>
  );
}
