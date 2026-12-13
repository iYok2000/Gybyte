import type { NextConfig } from "next";

// The Go API (apps/api) is served under the same origin as the dashboard through this
// rewrite, so the HttpOnly session cookie set by Go is first-party and SameSite=Lax works.
// The LINE webhook should point at the Go API directly in production, not at this proxy.
const apiOrigin = process.env.API_ORIGIN ?? "http://localhost:8080";

const nextConfig: NextConfig = {
  cacheComponents: true,
  partialPrefetching: true,
  turbopack: {
    rules: {
      "*.css": {
        loaders: ["@tailwindcss/turbopack"],
        as: "*.css",
      },
    },
  },
  async rewrites() {
    return [{ source: "/api/v1/:path*", destination: `${apiOrigin}/api/v1/:path*` }];
  },
};

export default nextConfig;
