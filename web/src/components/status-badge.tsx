import { Badge } from "@/components/ui/badge";
import type { MigrationStatus } from "@/lib/data";
import { cn } from "@/lib/utils";

const LABELS: Record<MigrationStatus, string> = {
  QUEUED: "Queued",
  SCANNING: "Scanning",
  IN_PROGRESS: "In progress",
  PAUSED: "Paused",
  CANCEL_REQUESTED: "Cancelling",
  ACTION_REQUIRED: "Action required",
  AWAITING_APPROVAL: "Awaiting approval",
  COMPLETED: "Completed",
  PARTIALLY_COMPLETED: "Partially completed",
  FAILED: "Failed",
  CANCELLED: "Cancelled",
};

const VARIANTS: Record<MigrationStatus, "default" | "secondary" | "outline" | "destructive"> = {
  QUEUED: "outline",
  SCANNING: "secondary",
  IN_PROGRESS: "default",
  PAUSED: "outline",
  CANCEL_REQUESTED: "outline",
  ACTION_REQUIRED: "destructive",
  AWAITING_APPROVAL: "secondary",
  COMPLETED: "secondary",
  PARTIALLY_COMPLETED: "outline",
  FAILED: "destructive",
  CANCELLED: "outline",
};

/** Extra colour classes per status (monochrome base + semantic accents). */
const ACCENTS: Partial<Record<MigrationStatus, string>> = {
  IN_PROGRESS: "border-transparent bg-yellow-400 text-black hover:bg-yellow-400/90",
  COMPLETED:
    "border-transparent bg-[#10b981] text-white hover:bg-[#10b981]/90 dark:bg-[#34d399] dark:text-black",
  PARTIALLY_COMPLETED:
    "border-transparent bg-orange-500 text-white hover:bg-orange-500/90",
  FAILED: "border-transparent bg-red-600! text-white hover:bg-red-600/90",
  ACTION_REQUIRED: "border-transparent bg-red-600! text-white hover:bg-red-600/90",
  CANCELLED: "border-transparent bg-red-600! text-white hover:bg-red-600/90",
};

const DOT: Partial<Record<MigrationStatus, string>> = {
  IN_PROGRESS: "bg-white",
  COMPLETED: "bg-white",
  PARTIALLY_COMPLETED: "bg-white",
  FAILED: "bg-white",
  ACTION_REQUIRED: "bg-white",
  CANCELLED: "bg-white",
};

export function StatusBadge({
  status,
  className,
}: {
  status: MigrationStatus;
  className?: string;
}) {
  return (
    <Badge variant={VARIANTS[status]} className={cn(ACCENTS[status], "font-normal", className)}>
      <span className={cn("size-1.5 rounded-full bg-current", DOT[status])} />
      {LABELS[status]}
    </Badge>
  );
}

/** Green “Verified” pill used for per-item verification states. */
export function VerifiedBadge({ className }: { className?: string }) {
  return (
    <Badge
      variant="secondary"
      className={cn(
        "verify-pop border-transparent bg-[#10b981] font-normal text-white hover:bg-[#10b981]/90 dark:bg-[#34d399] dark:text-black",
        className,
      )}
    >
      <span className="size-1.5 rounded-full bg-white" />
      Verified
    </Badge>
  );
}
