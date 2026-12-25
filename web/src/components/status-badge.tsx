import { Badge } from "@/components/ui/badge";
import type { MigrationStatus } from "@/lib/data";
import { cn } from "@/lib/utils";

const LABELS: Record<MigrationStatus, string> = {
  QUEUED: "Queued",
  SCANNING: "Scanning",
  IN_PROGRESS: "In progress",
  PAUSED: "Paused",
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
  ACTION_REQUIRED: "destructive",
  AWAITING_APPROVAL: "secondary",
  COMPLETED: "default",
  PARTIALLY_COMPLETED: "outline",
  FAILED: "destructive",
  CANCELLED: "outline",
};

export function StatusBadge({
  status,
  className,
}: {
  status: MigrationStatus;
  className?: string;
}) {
  return (
    <Badge variant={VARIANTS[status]} className={cn("font-normal", className)}>
      <span
        className={cn(
          "size-1.5 rounded-full",
          status === "COMPLETED" || status === "IN_PROGRESS"
            ? "bg-background"
            : "bg-current",
        )}
      />
      {LABELS[status]}
    </Badge>
  );
}
