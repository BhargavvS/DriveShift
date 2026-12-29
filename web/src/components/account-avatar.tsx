import { Avatar, AvatarFallback } from "@/components/ui/avatar";
import { cn } from "@/lib/utils";

const COLORS = [
  { bg: "#1d4ed8", fg: "#ffffff" },
  { bg: "#06b6d4", fg: "#ffffff" },
  { bg: "#10b981", fg: "#ffffff" },
  { bg: "#f59e0b", fg: "#111827" },
  { bg: "#8b5cf6", fg: "#ffffff" },
  { bg: "#64748b", fg: "#ffffff" },
];

/** Coloured initial avatar (Google-account style), colour derived from email. */
export function AccountAvatar({
  email,
  displayName,
  className,
}: {
  email: string;
  displayName?: string;
  className?: string;
}) {
  const hash = [...email].reduce((s, c) => s + c.charCodeAt(0), 0);
  const color = COLORS[hash % COLORS.length];
  const initials = (displayName ?? email).slice(0, 2).toUpperCase();
  return (
    <Avatar className={cn("size-9 shrink-0", className)}>
      <AvatarFallback
        className="text-xs font-semibold"
        style={{ backgroundColor: color.bg, color: color.fg }}
      >
        {initials}
      </AvatarFallback>
    </Avatar>
  );
}
