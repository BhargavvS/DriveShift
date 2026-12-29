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
import type { Account, MigrationRecord } from "@/lib/data";

export type LoadState = "loading" | "ready" | "unauthenticated" | "error";

const PAGE_SIZE = 50;

async function loadAccountsWithStorage(): Promise<Account[]> {
  const accs = await apiFetch<ApiEnvelope<ApiAccount>>("/api/v1/accounts");
  const storages = await Promise.allSettled(
    accs.items.map((a) =>
      apiFetch<ApiStorage>(`/api/v1/accounts/${a.id}/storage`),
    ),
  );
  return accs.items.map((a, i) =>
    mapAccount(a, storages[i].status === "fulfilled" ? storages[i].value : undefined),
  );
}

export function useMigrationsList() {
  const [state, setState] = useState<LoadState>("loading");
  const [migrations, setMigrations] = useState<MigrationRecord[]>([]);
  const [accounts, setAccounts] = useState<Account[]>([]);
  const [total, setTotal] = useState(0);
  const [error, setError] = useState<string | null>(null);
  const [loadingMore, setLoadingMore] = useState(false);
  const [reloadKey, setReloadKey] = useState(0);
  const pageRef = useRef(1);
  const accountsByIdRef = useRef(new Map<string, Account>());
  const retry = useCallback(() => setReloadKey((k) => k + 1), []);

  useEffect(() => {
    let cancelled = false;
    pageRef.current = 1;
    (async () => {
      try {
        const [accs, migs] = await Promise.all([
          loadAccountsWithStorage(),
          apiFetch<ApiEnvelope<ApiMigration>>(
            `/api/v1/migrations?page=1&pageSize=${PAGE_SIZE}`,
          ),
        ]);
        if (cancelled) return;
        const byId = new Map(accs.map((a) => [a.id, a]));
        accountsByIdRef.current = byId;
        setAccounts(accs);
        setMigrations(migs.items.map((m) => mapMigration(m, byId)));
        setTotal(migs.pagination?.total ?? migs.items.length);
        setState("ready");
      } catch (e) {
        if (cancelled) return;
        if (e instanceof ApiError && e.status === 401) setState("unauthenticated");
        else {
          setError(e instanceof Error ? e.message : "Could not load migrations.");
          setState("error");
        }
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [reloadKey]);

  const loadMore = useCallback(async () => {
    if (loadingMore) return;
    const nextPage = pageRef.current + 1;
    setLoadingMore(true);
    try {
      const migs = await apiFetch<ApiEnvelope<ApiMigration>>(
        `/api/v1/migrations?page=${nextPage}&pageSize=${PAGE_SIZE}`,
      );
      pageRef.current = nextPage;
      setMigrations((prev) => [
        ...prev,
        ...migs.items.map((m) => mapMigration(m, accountsByIdRef.current)),
      ]);
      setTotal(migs.pagination?.total ?? total);
    } catch {
      // Keep already-loaded rows; the button stays available for a retry.
    } finally {
      setLoadingMore(false);
    }
  }, [loadingMore, total]);

  const hasMore = migrations.length < total;

  return { state, migrations, accounts, total, hasMore, loadingMore, loadMore, error, retry };
}
