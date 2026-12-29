import { formatBytes, type Account } from "@/lib/data";

const COLORS = ["#1d4ed8", "#06b6d4", "#10b981", "#f59e0b", "#8b5cf6", "#64748b"];

/** Per-account storage donut (hand-rolled SVG, palette colours per account). */
export function StorageDonut({ accounts }: { accounts: Account[] }) {
  const usable = accounts.filter((a) => a.storageAvailable);
  const used = usable.map((a) => a.quotaUsedBytes);
  const total = used.reduce((s, v) => s + v, 0);

  if (total <= 0) {
    return <p className="text-sm text-muted-foreground">No storage data yet.</p>;
  }

  const R = 52;
  const C = 2 * Math.PI * R;
  const offsets = used.map((_, idx) =>
    used.slice(0, idx).reduce((s, v) => s + v, 0) * (C / total),
  );
  const segments = usable.map((a, i) => {
    const frac = a.quotaUsedBytes / total;
    return { color: COLORS[i % COLORS.length], frac, dash: frac * C, offset: offsets[i], account: a };
  });

  return (
    <div className="flex flex-col items-center gap-4 sm:flex-row sm:gap-6">
      <svg width="132" height="132" viewBox="0 0 132 132" role="img" aria-label="Storage distribution across accounts" className="shrink-0 -rotate-90">
        <circle cx="66" cy="66" r={R} fill="none" strokeWidth="16" className="stroke-muted" />
        {segments.map((s) => (
          <circle
            key={s.account.id}
            cx="66"
            cy="66"
            r={R}
            fill="none"
            stroke={s.color}
            strokeWidth="16"
            strokeDasharray={`${Math.max(0, s.dash - 2)} ${C - Math.max(0, s.dash - 2)}`}
            strokeDashoffset={-s.offset}
          />
        ))}
      </svg>
      <div className="flex min-w-0 flex-1 flex-col gap-2">
        <p className="text-sm">
          <span className="font-semibold">{formatBytes(total)}</span>{" "}
          <span className="text-muted-foreground">used across {usable.length} accounts</span>
        </p>
        {segments.map((s) => (
          <div key={s.account.id} className="flex items-center gap-2 text-sm">
            <span className="size-2.5 shrink-0 rounded-full" style={{ backgroundColor: s.color }} />
            <span className="min-w-0 flex-1 truncate">{s.account.email}</span>
            <span className="font-mono text-xs text-muted-foreground tabular-nums">
              {Math.round(s.frac * 100)}%
            </span>
          </div>
        ))}
      </div>
    </div>
  );
}
