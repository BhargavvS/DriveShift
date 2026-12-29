import {
  FileArchiveIcon,
  FileIcon,
  FileImageIcon,
  FileSpreadsheetIcon,
  FileTextIcon,
  FileVideoIcon,
  FolderIcon,
  Link2Icon,
} from "lucide-react";
import { cn } from "@/lib/utils";

interface FileKind {
  Icon: typeof FileIcon;
  tile: string;
  icon: string;
}

function kindFor(name: string, mimeType?: string): FileKind {
  if (mimeType === "application/vnd.google-apps.folder" || name.endsWith("/"))
    return { Icon: FolderIcon, tile: "border-amber-200 bg-amber-50 dark:border-amber-500/20 dark:bg-amber-500/10", icon: "fill-amber-400 text-amber-600 dark:text-amber-400" };
  if (mimeType === "application/vnd.google-apps.shortcut")
    return { Icon: Link2Icon, tile: "border-slate-200 bg-slate-50 dark:border-white/10 dark:bg-white/5", icon: "text-slate-500" };
  const ext = name.split(".").pop()?.toLowerCase() ?? "";
  if (mimeType === "application/pdf" || ext === "pdf")
    return { Icon: FileTextIcon, tile: "border-red-200 bg-red-50 dark:border-red-500/20 dark:bg-red-500/10", icon: "text-red-600 dark:text-red-400" };
  if (mimeType?.startsWith("image/") || ["png", "jpg", "jpeg", "gif", "webp", "svg"].includes(ext))
    return { Icon: FileImageIcon, tile: "border-purple-200 bg-purple-50 dark:border-purple-500/20 dark:bg-purple-500/10", icon: "text-purple-600 dark:text-purple-400" };
  if (mimeType?.startsWith("video/") || ["mp4", "mov", "mkv", "webm"].includes(ext))
    return { Icon: FileVideoIcon, tile: "border-fuchsia-200 bg-fuchsia-50 dark:border-fuchsia-500/20 dark:bg-fuchsia-500/10", icon: "text-fuchsia-600 dark:text-fuchsia-400" };
  if (["zip", "rar", "7z", "tar", "gz"].includes(ext))
    return { Icon: FileArchiveIcon, tile: "border-amber-200 bg-amber-50 dark:border-amber-500/20 dark:bg-amber-500/10", icon: "text-amber-700 dark:text-amber-400" };
  if (["xlsx", "xls", "csv", "sheet"].includes(ext) || mimeType?.includes("spreadsheet"))
    return { Icon: FileSpreadsheetIcon, tile: "border-green-200 bg-green-50 dark:border-green-500/20 dark:bg-green-500/10", icon: "text-green-700 dark:text-green-400" };
  if (["docx", "doc", "txt", "md"].includes(ext))
    return { Icon: FileTextIcon, tile: "border-blue-200 bg-blue-50 dark:border-blue-500/20 dark:bg-blue-500/10", icon: "text-blue-600 dark:text-blue-400" };
  return { Icon: FileIcon, tile: "border-border bg-muted/60", icon: "text-muted-foreground" };
}

/** Drive-style coloured file-type tile. */
export function FileIconTile({
  name,
  mimeType,
  className,
}: {
  name: string;
  mimeType?: string;
  className?: string;
}) {
  const { Icon, tile, icon } = kindFor(name, mimeType);
  return (
    <span
      className={cn(
        "flex size-8 shrink-0 items-center justify-center rounded-md border bg-card/70 backdrop-blur",
        tile,
        className,
      )}
    >
      <Icon className={cn("size-4", icon)} />
    </span>
  );
}
