#!/usr/bin/env node
/**
 * Q-Bench VM reverse proxy — single origin on :3000 → loopback UI + Go API.
 * Routes:
 *   /api/v1/*, /healthz  → QBENCH_BACKEND_URL (default http://127.0.0.1:8080)
 *   /*                  → QBENCH_UI_URL (default http://127.0.0.1:3001)
 * TLS: if QBENCH_TLS_CERT+KEY exist, serves https; else http with warning (org-wide requires https).
 * SSE: streams without buffering; proxy timeouts long (no buffering).
 * Redaction: never log Authorization/Cookie/X-NuToken bodies.
 */
import http from "node:http";
import https from "node:https";
import fs from "node:fs";
import { URL } from "node:url";

const PUBLIC_PORT = parseInt(process.env.QBENCH_PUBLIC_PORT || "3000", 10);
const UI_URL = process.env.QBENCH_UI_URL || "http://127.0.0.1:3001";
const BACKEND_URL = process.env.QBENCH_BACKEND_URL || "http://127.0.0.1:8080";
const CERT = process.env.QBENCH_TLS_CERT || "";
const KEY = process.env.QBENCH_TLS_KEY || "";
const HOST = process.env.QBENCH_PROXY_HOST || "0.0.0.0";

const ui = new URL(UI_URL);
const backend = new URL(BACKEND_URL);

function isApi(pathname) {
  return pathname === "/healthz" || pathname.startsWith("/api/v1") || pathname === "/api/v1";
}

function redactHeaders(h) {
  const c = { ...h };
  if (c.authorization) c.authorization = "[redacted]";
  if (c.cookie) c.cookie = "[redacted]";
  if (c["x-nutoken"]) c["x-nutoken"] = "[redacted]";
  return c;
}

function proxy(req, res, target) {
  const opts = {
    hostname: target.hostname,
    port: target.port,
    path: req.url,
    method: req.method,
    headers: { ...req.headers, host: `${target.hostname}:${target.port}` },
    timeout: 0,
  };
  const proto = target.protocol === "https:" ? https : http;
  const proxyReq = proto.request(opts, (proxyRes) => {
    // Never buffer: pipe directly, preserve SSE headers
    const headers = { ...proxyRes.headers };
    // Ensure we don't buffer SSE
    if (headers["content-type"]?.includes("text/event-stream")) {
      headers["cache-control"] = headers["cache-control"] || "no-cache";
      headers["connection"] = "keep-alive";
      headers["x-accel-buffering"] = "no";
    }
    res.writeHead(proxyRes.statusCode, headers);
    proxyRes.pipe(res, { end: true });
  });
  proxyReq.on("error", (err) => {
    if (!res.headersSent) {
      res.writeHead(502, { "content-type": "application/json" });
      res.end(JSON.stringify({ message: "Bad gateway", code: "proxy_error" }));
    } else {
      res.end();
    }
    console.error(`proxy error ${req.method} ${req.url} → ${target.host}: ${err.message} headers=${JSON.stringify(redactHeaders(req.headers))}`);
  });
  // Stream request body
  req.pipe(proxyReq, { end: true });
  // Long timeout for SSE (disable)
  proxyReq.setTimeout(0);
  res.on("close", () => proxyReq.destroy());
  req.on("aborted", () => proxyReq.destroy());
}

function handler(req, res) {
  const url = new URL(req.url, `http://${req.headers.host || "localhost"}`);
  const target = isApi(url.pathname) ? backend : ui;
  // CORS passthrough: backend handles CORS, but we add Vary for caching
  proxy(req, res, target);
}

let server;
if (CERT && KEY && fs.existsSync(CERT) && fs.existsSync(KEY)) {
  const opts = { cert: fs.readFileSync(CERT), key: fs.readFileSync(KEY) };
  server = https.createServer(opts, handler);
  console.log(`qbench-proxy: https on ${HOST}:${PUBLIC_PORT} → UI ${UI_URL} + backend ${BACKEND_URL} (TLS ${CERT})`);
} else {
  if (CERT || KEY) console.warn(`qbench-proxy: TLS cert/key configured but not found (cert=${CERT} key=${KEY}), falling back to http. Org-wide use requires https with trusted cert.`);
  else console.warn("qbench-proxy: serving http (QBENCH_TLS_CERT/KEY not set). Org-wide use must use https with trusted cert; http only for isolated local dev.");
  server = http.createServer(handler);
  console.log(`qbench-proxy: http on ${HOST}:${PUBLIC_PORT} → UI ${UI_URL} + backend ${BACKEND_URL}`);
}

server.timeout = 0;
server.keepAliveTimeout = 0;
server.headersTimeout = 0;

server.listen(PUBLIC_PORT, HOST, () => {
  console.log(`qbench-proxy listening on ${HOST}:${PUBLIC_PORT}`);
});

process.on("SIGTERM", () => server.close(() => process.exit(0)));
process.on("SIGINT", () => server.close(() => process.exit(0)));
