export interface VelocityPoint {
  t: number;
  done: number;
}

/** Tiny hand-rolled SVG sparkline of verified-items over time (no chart lib). */
export function VelocitySparkline({ points }: { points: VelocityPoint[] }) {
  const W = 280;
  const H = 56;
  const PAD = 4;
  if (points.length < 2) {
    return (
      <svg viewBox={`0 0 ${W} ${H}`} className="h-14 w-full" role="img" aria-label="Transfer velocity — collecting data">
        <line x1={PAD} y1={H / 2} x2={W - PAD} y2={H / 2} stroke="currentColor" strokeOpacity="0.25" strokeDasharray="3 3" />
      </svg>
    );
  }
  const t0 = points[0].t;
  const t1 = points[points.length - 1].t;
  const max = Math.max(...points.map((p) => p.done), 1);
  const xy = points.map((p) => {
    const x = PAD + ((p.t - t0) / Math.max(1, t1 - t0)) * (W - PAD * 2);
    const y = H - PAD - (p.done / max) * (H - PAD * 2);
    return `${x.toFixed(1)},${y.toFixed(1)}`;
  });
  return (
    <svg viewBox={`0 0 ${W} ${H}`} className="h-14 w-full" role="img" aria-label="Transfer velocity over time">
      <defs>
        <linearGradient id="velocity-fill" x1="0" y1="0" x2="1" y2="0">
          <stop offset="0%" stopColor="#1d4ed8" stopOpacity="0.85" />
          <stop offset="100%" stopColor="#06b6d4" stopOpacity="0.85" />
        </linearGradient>
      </defs>
      <polygon points={`${PAD},${H - PAD} ${xy.join(" ")} ${W - PAD},${H - PAD}`} fill="#06b6d4" opacity="0.12" />
      <polyline points={xy.join(" ")} fill="none" stroke="url(#velocity-fill)" strokeWidth="2" strokeLinejoin="round" strokeLinecap="round" />
    </svg>
  );
}
