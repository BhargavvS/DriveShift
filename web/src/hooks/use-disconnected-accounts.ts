"use client";

import { useSyncExternalStore } from "react";
import { DISCONNECTED_STORE_KEY, loadDisconnectedIds } from "@/lib/data";

const EMPTY_IDS: string[] = [];
let cachedRaw: string | null | undefined;
let cachedValue: string[] = EMPTY_IDS;

function getSnapshot(): string[] {
  const raw = localStorage.getItem(DISCONNECTED_STORE_KEY);
  if (raw !== cachedRaw) {
    cachedRaw = raw;
    cachedValue = loadDisconnectedIds();
  }
  return cachedValue;
}

/** IDs of accounts disconnected in this browser (demo store; API-backed later). */
export function useDisconnectedAccountIds(): string[] {
  return useSyncExternalStore(
    (onStoreChange) => {
      window.addEventListener("storage", onStoreChange);
      window.addEventListener("driveshift:accounts-changed", onStoreChange);
      return () => {
        window.removeEventListener("storage", onStoreChange);
        window.removeEventListener(
          "driveshift:accounts-changed",
          onStoreChange,
        );
      };
    },
    getSnapshot,
    () => EMPTY_IDS,
  );
}
