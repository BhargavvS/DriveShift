"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import { apiFetch, ApiError } from "@/lib/api";
import {
  mapAccount,
  mapMigration,
  type ApiAccount,
  type ApiEnvelope,
  type ApiMigration,
  type ApiStorage,
} from "@/lib/api-types";
import type { Account, MigrationRecord, MigrationStatus } from "@/lib/data";

export interface Me {
  id: string;
  email: string;
  displayName: string;
}

export interface MigrationDetail {
  id: string;
  status: MigrationStatus;
  currentPhase: string;
  scanStatus?: string;
  folderStructure?: string;
  sourceEmail?: string;
  destinationEmail?: string;
  createdAt?: string;
  progress?: {
    scanComplete: boolean;
    totalItems: number;
    totalFiles: number;
    totalFolders: number;
    verifiedFiles: number;
    verifiedFolders: number;
    failedItems: number;
    blockedItems: number;
    pendingItems: number;
  };
  warnings?: { code: string; message: string }[];
  cleanup?: {
    intent: string;
    action: string | null;
    cleanupStatus: string;
    trashed: number;
    skipped: number;
    failed: number;
  };
}

export type DashboardState = "loading" | "ready" | "unauthenticated" | "error";

export function useDashboardData() {
  const [state, setState] = useState<DashboardState>("loading");
  const [user, setUser] = useState<Me | null>(null);
  const [accounts, setAccounts] = useState<Account[]>([]);
  const [migrations, setMigrations] = useState<MigrationRecord[]>([]);
  const [activeDetail, setActiveDetail] = useState<MigrationDetail | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [reloadKey, setReloadKey] = useState(0);
  const retry = useCallback(() => setReloadKey((k) => k + 1), []);

  useEffect(() => {
    let cancelled = false;
    (async () => {
      try {
        // /me, /accounts and /migrations are independent — fetch in parallel
        // instead of a sequential waterfall (each hop is a network round trip;
        // storage below additionally waits on live Google quota calls).
        const [me, accRes, migRes] = await Promise.all([
          apiFetch<Me>("/api/v1/me"),
          apiFetch<ApiEnvelope<ApiAccount>>("/api/v1/accounts"),
          apiFetch<ApiEnvelope<ApiMigration>>("/api/v1/migrations?pageSize=20"),
        ]);

        const active = migRes.items.find((m) =>
          ["QUEUED", "SCANNING", "IN_PROGRESS"].includes(m.status),
        );
        // Storage (parallel per account) and the active migration's detail
        // are also independent of each other.
        const [storages, detail] = await Promise.all([
          Promise.allSettled(
            accRes.items.map((a) =>
              apiFetch<ApiStorage>(`/api/v1/accounts/${a.id}/storage`),
            ),
          ),
          active
            ? apiFetch<MigrationDetail>(`/api/v1/migrations/${active.id}`).catch(
                () => null,
              )
            : Promise.resolve(null),
        ]);
        const mapped = accRes.items.map((a, i) =>
          mapAccount(a, storages[i].status === "fulfilled" ? storages[i].value : undefined),
        );
        const byId = new Map(mapped.map((a) => [a.id, a]));
        const list = migRes.items.map((m) => mapMigration(m, byId));
        if (cancelled) return;
        setUser(me);
        setAccounts(mapped);
        setMigrations(list);
        setActiveDetail(detail);
        setState("ready");
      } catch (e) {
        if (cancelled) return;
        if (e instanceof ApiError && e.status === 401) {
          setState("unauthenticated");
        } else {
          setError(e instanceof Error ? e.message : "Could not load the dashboard.");
          setState("error");
        }
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [reloadKey]);

  return { state, user, accounts, migrations, activeDetail, error, retry };
}

const TERMINAL = new Set(["COMPLETED", "PARTIALLY_COMPLETED", "FAILED", "CANCELLED"]);

/** Live polling for one migration detail (hero + detail page share this). */
export function useMigrationDetail(id: string | undefined) {
  const [detail, setDetail] = useState<MigrationDetail | null>(null);
  const timer = useRef<number | null>(null);

  const refresh = useCallback(async () => {
    if (!id) return null;
    try {
      const d = await apiFetch<MigrationDetail>(`/api/v1/migrations/${id}`);
      setDetail(d);
      return d;
    } catch {
      return null;
    }
  }, [id]);

  useEffect(() => {
    if (!id) return;
    let cancelled = false;
    const poll = async () => {
      const d = await refresh();
      if (cancelled) return;
      if (d && TERMINAL.has(d.status)) {
        if (timer.current) window.clearInterval(timer.current);
        timer.current = null;
      }
    };
    void poll(); // fetch-in-effect-continuation (allowed); setState happens post-await
    timer.current = window.setInterval(() => void poll(), 3000);
    return () => {
      cancelled = true;
      if (timer.current) window.clearInterval(timer.current);
    };
  }, [id, refresh]);

  return { detail, refresh };
}
