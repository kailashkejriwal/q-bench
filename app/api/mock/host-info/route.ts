export async function GET() {
  // Mock host specs resembling a real benchmark host; used when backend is not running
  return Response.json({
    hostname: "qbench-dev",
    os: "darwin",
    arch: "arm64",
    cpuCores: 10,
    cpuModel: "Apple M1 Pro",
    memoryTotalBytes: 17179869184,
    memoryAvailableBytes: 8589934592,
    diskTotalBytes: 494384795648,
    diskFreeBytes: 13994115072,
    diskUsedBytes: 480390680576,
    goVersion: "go1.22.0",
    qdrantCpus: "",
    qdrantMemory: "",
  });
}
