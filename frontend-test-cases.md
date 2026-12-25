# DriveShift — Frontend Test Cases

> Scope: `web/` (Next.js 16 + Tailwind v4 + shadcn/ui Base-UI). Requirements
> trace to `implementation.md` FR1–FR17 and contracts in `apiDesign.md`.
> **Status legend:** ✅ **Passed (executed)** · 🟡 **Manual pending** (steps
> defined, click-through not yet automated) · ⛔ **Blocked** (needs Go API).
> Nothing below claims an automated E2E result that was not actually run.

| Field | Value |
|---|---|
| Last executed | 25 Dec 2026 (glass UI build) |
| Environments | Local production build (`next start -p 3100`), headless Chrome screenshots |
| Data | Typed placeholder data mirroring `apiDesign.md` (backend not yet wired) |

---

## 1. Executed evidence (this session)

| ID | Check | Command / method | Result |
|---|---|---|---|
| E1 | Lint (ESLint, incl. React-hooks rules) | `npm.cmd run lint` in `web/` | ✅ Pass (fixed: set-state-in-effect via `useSyncExternalStore`, unused imports, generated `use-mobile` initializer) |
| E2 | Production build + TypeScript | `npm.cmd run build` | ✅ Pass — routes `/`, `/dashboard`, `/migrate`, `/history`, `/login` prerendered static; zero TS errors (Base-UI `render` prop + array `ToggleGroup` values applied) |
| E3 | Scripted HTTP smoke (post-glass) | Python `urllib` GETs vs `next start`, asserting status + content | ✅ `/dashboard` 200 (Dashboard, Connected accounts, **Disconnect**, Demo data) · `/migrate` 200 (Browse, Load more, Search by name) · `/history` 200 (Needs attention, Action required) · `/login` 200 (Sign in with Google) |
| E4 | Visual screenshot — Dashboard (dark, glass) | Headless Chrome 1440×950 | ✅ Inspected: black sidebar, glass cards, Disconnect buttons visible per account, Sun toggle icon, status badges |
| E5 | Visual screenshots — Migrate + Login (pre-glass build) | Headless Chrome 1440×950 | ✅ Inspected: wizard browser renders rows/pagination; login split panel renders (re-verified by E3 content on glass build) |
| E6 | Turbopack root warning | Build output | ✅ Fixed (`turbopack.root = __dirname` in `web/next.config.ts`); subsequent builds warning-free |
| E7 | Server cleanly stopped after smoke tests | `taskkill` process tree | ✅ No orphan server left running |

**Not yet executed:** browser click automation (no Playwright/Cypress in the
project yet), real-API integration tests (backend unimplemented). Those are
listed as 🟡/⛔ below rather than claimed.

---

## 2. Authentication & entry (FR1 UI surface)

| ID | Scenario | Steps | Expected | Status |
|---|---|---|---|---|
| TC-AUTH-01 | Root redirect | Visit `/` | Redirects to `/dashboard` | ✅ E2/E3 (route table + build) |
| TC-AUTH-02 | Sign-in CTA | On `/login`, click **Sign in with Google** | Navigates to `/dashboard` (demo). Real build: `302` to Google via `/api/v1/auth/login` | 🟡 Manual click pending; link target code-reviewed |
| TC-AUTH-03 | Session expiry UX | (API era) expire cookie, request `/api/v1/me` | `401` → frontend returns user to `/login?returnTo=…` | ⛔ Blocked (API) |
| TC-AUTH-04 | Sign-out | Sidebar footer logout icon | Goes to `/login`; real build also revokes session (`POST /api/v1/auth/logout` → `204`) | 🟡 Manual pending (link only in demo) |

## 3. Shell, theme & glass (FR16/FR17 UI surface)

| ID | Scenario | Steps | Expected | Status |
|---|---|---|---|---|
| TC-UI-01 | Sidebar navigation | Click Dashboard → Migrate → History in sidebar | Active item inverts (black pill, white text); header title follows page; content swaps without full reload | ✅ Render-verified E4/E5; 🟡 click-through pending |
| TC-UI-02 | Sidebar collapse | Toggle sidebar (header button / Ctrl+B) | Collapses to icon rail; expands back; state persists via cookie (shadcn) | 🟡 Manual pending |
| TC-UI-03 | Mobile sidebar | Narrow viewport (<768px) | Sidebar becomes overlay sheet via trigger; nav reachable | 🟡 Manual pending |
| TC-UI-04 | Dark mode toggle | Click Moon icon (header or login) | App flips to dark tokens; icon becomes Sun; choice persists across reload (`localStorage driveshift-theme`) | ✅ Dark rendering screenshot-verified E4; 🟡 click+persist manual pending |
| TC-UI-05 | System preference default | Clear storage, load with OS dark | Dark applied pre-hydration (inline script), no white flash | ✅ Code + headless-dark render E4; light-forced screenshot not capturable headless (flag unsupported) |
| TC-UI-06 | Glass surfaces | Inspect any page | Cards/sidebar/header translucent with backdrop blur over gradient backdrop; borders stay visible in both modes | ✅ E4 (dark); 🟡 light visual pending |

## 4. Dashboard (FR16 read surface)

| ID | Scenario | Steps | Expected | Status |
|---|---|---|---|---|
| TC-DASH-01 | Stat cards | Open `/dashboard` | 4 cards: accounts (3, source/destination-ready counts), files transferred (594), completed (1/4), storage tracked (26.1 GB) | ✅ E3/E4 |
| TC-DASH-02 | Active migration spotlight | Open `/dashboard` | College → Personal card: IN_PROGRESS badge, 71% bar, Files 127/186, Folders 14/14, size | ✅ E4 |
| TC-DASH-03 | Account storage bars | Inspect Connected accounts | Per-account progress = used/total (61/14/99%); college flagged “nearly full” in role note | ✅ E4 |
| TC-DASH-04 | Recent migrations list | Inspect Recent migrations | Latest 5 rows with mini progress + status badges; account-switch of demo store reflected (hook) | ✅ E4; 🟡 post-create refresh manual pending |
| TC-DASH-05 | Quick actions | Click **New migration** / **Connect account** | Routes to `/migrate` / scrolls to `#accounts` | ✅ Targets in E2 build; 🟡 click pending |

## 5. Connected accounts & disconnect (FR2 UI surface)

| ID | Scenario | Steps | Expected | Status |
|---|---|---|---|---|
| TC-ACCT-01 | Account roles | Open Dashboard accounts | Personal: Source+Destination · Work: Destination · College: Source only; statuses shown | ✅ E4 |
| TC-ACCT-02 | Disconnect — confirm | Click **Disconnect** on an account → dialog → **Disconnect** | Row becomes `Disconnected` (credentials-removed note, dimmed storage), persisted in `localStorage` so it survives reload | 🟡 Manual pending (button render verified E3/E4) |
| TC-ACCT-03 | Disconnect — cancel | Open dialog → **Cancel** | No state change; dialog closes | 🟡 Manual pending |
| TC-ACCT-04 | Reconnect | On a disconnected row, click **Reconnect** | Row returns to ACTIVE with role badges; removed from disconnected store | 🟡 Manual pending |
| TC-ACCT-05 | Picker exclusion | Disconnect Work account → open `/migrate` step 2 | Work card disabled: “Disconnected — reconnect from the Dashboard”; source picker likewise excludes disconnected source accounts | 🟡 Manual pending (logic code-reviewed) |
| TC-ACCT-06 | Real-API disconnect semantics | (API era) `DELETE /api/v1/accounts/{id}` with `confirm:true`; repeat while a migration is active | `200 DISCONNECTED`; active-migration case → `409`; other user's ID → `404`; tokens never in response | ⛔ Blocked (API) |

## 6. Migrate wizard (FR4/FR5/FR7/FR8/FR9 UI surface)

| ID | Scenario | Steps | Expected | Status |
|---|---|---|---|---|
| TC-MIG-01 | Stepper gating | Open `/migrate` | Step 1 active; **Continue** disabled until ≥1 explicit root selected | ✅ E3 (initial render: “Nothing selected yet”) |
| TC-MIG-02 | Browse + folder navigation | Click folder `College`, then breadcrumb `My Drive` | Contents swap; breadcrumb updates; back-jump works | ✅ Render E5; 🟡 clicks pending |
| TC-MIG-03 | Pagination | Click **Load more** repeatedly in a folder | +4 items per click, appended in place, button hides at end with remaining count | ✅ Button/render E3; 🟡 click pending |
| TC-MIG-04 | Name search | Type `project` in browser search | Only matching names in current folder listed; clearing restores list | 🟡 Manual pending |
| TC-MIG-05 | File selection | Check `resume-final.pdf` | Selection bar: “1 selected … ≈ size”; Continue enables | 🟡 Manual pending |
| TC-MIG-06 | Folder subsumption (FR5) | Check folder `College`, browse inside it | Descendants show locked **Included** badges, checkboxes disabled; unchecking the folder clears the whole branch (no resurrection) | 🟡 Manual pending (logic unit-reviewed) |
| TC-MIG-07 | Shortcut handling | Inspect “Team Shared (shortcut)” row | Badge shown; checkbox disabled; cannot be selected | ✅ Render E5 (row + badge in tree) |
| TC-MIG-08 | Preview ≠ selection | Click 👁 on a PDF → **Close** without selecting | Preview dialog shows metadata; selection count unchanged | 🟡 Manual pending |
| TC-MIG-09 | Preview select action | In preview dialog click **Select to migrate** | Item becomes selected; dialog closes | 🟡 Manual pending |
| TC-MIG-10 | Source switch clears selection | Select items → switch source account pill | Selection empties (FR4 concurrency rule); browse resets to that account's root view | 🟡 Manual pending |
| TC-MIG-11 | Destination rules | Step 2: inspect cards | Source account disabled (“Current source”); read-only College disabled (“Not destination-ready”); free-space figures shown | 🟡 Manual pending (render code-reviewed) |
| TC-MIG-12 | Share guidance | Pick a destination | Alert names the destination email + manual-share instruction (D-01) | 🟡 Manual pending |
| TC-MIG-13 | Mode toggle | Toggle Preserve ⇄ Flatten | Exactly one pressed (Base-UI single toggle, array value); review step reflects choice | 🟡 Manual pending |
| TC-MIG-14 | Review + start | Step 3 → **Start migration** | Success screen with new migration ID; record persists (`localStorage`) and appears at top of History + Dashboard recents | 🟡 Manual pending (store code-reviewed) |
| TC-MIG-15 | Cleanup choice | Step 3 → choose “Trash source after verified copy” | Warning text about separate approval appears; default remains Keep | 🟡 Manual pending |

## 7. History (FR16 read/control surface)

| ID | Scenario | Steps | Expected | Status |
|---|---|---|---|---|
| TC-HIST-01 | Table rendering | Open `/history` | All demo migrations with emails, mode, %, size, status badges, View actions | ✅ E3 |
| TC-HIST-02 | Filters | Click Active / Completed / Needs attention | Rows filter per FR16 buckets (pending/running; completed; action/failed/partial) | 🟡 Manual pending |
| TC-HIST-03 | Search | Type `college` / a non-matching term | Rows narrow by title/emails; non-match → Empty state with “New migration” CTA | 🟡 Manual pending (Empty component wired) |
| TC-HIST-04 | Detail dialog | Click **View** on a row | Progress %, files/folders/failed counts, sample items, audit timeline render | 🟡 Manual pending |
| TC-HIST-05 | Pause / Resume | On an in-progress job: Pause → Resume | Status flips Paused → Queued in dialog + table (demo state) | 🟡 Manual pending |
| TC-HIST-06 | Cancel | On an active job: Cancel | Status becomes Cancelled; completed jobs offer no Cancel | 🟡 Manual pending |
| TC-HIST-07 | Retry failed | On a partial/failed job: **Retry failed items** | Status returns to Queued (real: `POST …/retry` → `202`, FR14 rules) | 🟡 Manual pending; ⛔ real semantics blocked (API) |
| TC-HIST-08 | Cleanup decision | On a completed job: Keep source / Trash source | Decision recorded in-dialog; real: one immutable approval (`POST …/approval`, FR15) | 🟡 Manual pending; ⛔ real blocked (API) |

## 8. API integration (all ⛔ until Go API exists)

| ID | Scenario | Expected (per `apiDesign.md`) |
|---|---|---|
| TC-API-01 | Unauthenticated data fetch | `401 UNAUTHENTICATED` → redirect to `/login` |
| TC-API-02 | Browser cursor tamper/expiry | `400 PAGE_TOKEN_INVALID` → UI resets to page 1 |
| TC-API-03 | Create migration | `202` with ID; replay with same `Idempotency-Key` returns same job; different body → `409` |
| TC-API-04 | Create with unshared root | `422` naming each root + destination email; **no** job created |
| TC-API-05 | Progress polling | Detail counts advance 3–5 s; polling stops at terminal status |
| TC-API-06 | Preview errors | Typed codes render states: `PREVIEW_TOO_LARGE` (413), `RANGE_NOT_SATISFIABLE` (416), `PREVIEW_EXPORT_UNSUPPORTED` (422) |
| TC-API-07 | Controls state conflicts | Invalid transitions → `409` naming current state; UI refetches |
| TC-API-08 | Cross-user resources | Other user's migration/account IDs → `404` everywhere |

## 9. Responsive & accessibility (manual checklist)

| ID | Check | Expected | Status |
|---|---|---|---|
| TC-A11Y-01 | Keyboard-only pass (Tab through sidebar → page actions) | Visible focus rings; logical order; dialogs trap focus and close on Esc | 🟡 Manual pending |
| TC-A11Y-02 | Icon-button labels | Every icon-only button has `aria-label` (preview, disconnect, theme toggle, sign-out) | ✅ Code-reviewed in source |
| TC-A11Y-03 | Checkbox labels | Row checkboxes announce “Select {name}” | ✅ Code-reviewed (`aria-label` wired) |
| TC-A11Y-04 | Mobile layout (375px) | Sidebar off-canvas via trigger; tables scroll/hide secondary columns; wizard stacks | 🟡 Manual pending |
| TC-A11Y-05 | Reduced motion / contrast | Text contrast ≥ AA on glass surfaces in both modes; no colour-only status meaning (badges carry text labels) | 🟡 Manual pending |

## 10. Regression checklist for future changes

1. `npm.cmd run lint` clean · 2. `npm.cmd run build` clean (all 5 routes) ·
3. HTTP smoke: 4 routes × 200 + key strings (E3 script) ·
4. Screenshot dashboard (dark default in headless; toggle to light manually) ·
5. Re-run TC-MIG-06/14 + TC-ACCT-02 click-throughs after any wizard/accounts change ·
6. When API lands: flip TC-API-01…08 to executed and replace placeholder data functions.

---

*Evidence summary: 7 executed checks (E1–E7) passed this session; interactive
click-through cases are defined above as 🟡 manual-pending, and API-dependent
cases as ⛔ blocked — none are claimed as automated passes.*
