"use client";

import { useSyncExternalStore } from "react";
import {
  STORE_KEY,
  mockMigrations,
  type MigrationRecord,
} from "@/lib/data";

let cachedRaw: string | null | undefined;
let cachedValue: MigrationRecord[] = mockMigrations;

function getSnapshot(): MigrationRecord[] {
  const raw = localStorage.getItem(STORE_KEY);
  if (raw !== cachedRaw) {
    cachedRaw = raw;
    cachedValue = raw
      ? [...(JSON.parse(raw) as MigrationRecord[]), ...mockMigrations]
      : mockMigrations;
  }
  return cachedValue;
}

/** Migrations from the local demo store + mocks; swap for API polling (FR16) later. */
export function useAllMigrations(): MigrationRecord[] {
  return useSyncExternalStore(
    (onStoreChange) => {
      window.addEventListener("storage", onStoreChange);
      return () => window.removeEventListener("storage", onStoreChange);
    },
    getSnapshot,
    () => mockMigrations,
  );
}
