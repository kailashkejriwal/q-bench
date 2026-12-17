import type { NextConfig } from "next";

const nextConfig: NextConfig = {
  reactStrictMode: true,
  async rewrites() {
    // In VM prod (QBENCH_PUBLIC_ORIGIN set) the outer TLS proxy on :3000 routes /api/v1 → Go,
    // so browser uses relative /api/v1. For local dev without outer proxy, Next can forward
    // same-origin /api/v1 to the backend loopback to avoid CORS. This is inactive unless
    // QBENCH_BACKEND_URL or default localhost:8080 is reachable.
    const backend = process.env.QBENCH_BACKEND_URL || "http://127.0.0.1:8080";
    return [
      { source: "/api/v1/:path*", destination: `${backend}/api/v1/:path*` },
      { source: "/healthz", destination: `${backend}/healthz` },
    ];
  },
};

export default nextConfig;
