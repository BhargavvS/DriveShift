import { NextResponse } from "next/server";
import type { NextRequest } from "next/server";

// "/" -> "/dashboard" at the edge. Doing this in middleware instead of a
// server-component redirect() avoids NEXT_REDIRECT being thrown during
// static prerender validation (cacheComponents flags it as a build error:
// "Could not validate `instant` ... NEXT_REDIRECT").
export function middleware(request: NextRequest) {
  return NextResponse.redirect(new URL("/dashboard", request.url));
}

export const config = {
  matcher: ["/"],
};
