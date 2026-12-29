// The redirect from "/" to "/dashboard" lives in middleware.ts (edge
// redirect) so this segment prerenders cleanly under cacheComponents.
// If middleware is ever bypassed, render nothing rather than throwing
// NEXT_REDIRECT during prerender validation.
export default function Home() {
  return null;
}
