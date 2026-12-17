import { AppShell } from "@/components/AppShell";
import { RunsList } from "@/components/RunsList";
import { NutanixPageHeader, NutanixTopNav } from "@/components/ui/NutanixComponents";

export default function RunsPage() {
  return (
    <AppShell
      header={
        <NutanixPageHeader title="Benchmark runs" description="Ongoing and queued runs — polled from the benchmark service. Reports are available once a run completes.">
          <NutanixTopNav items={[{ href: "/", label: "Configure" }, { href: "/runs", label: "Runs", active: true }]} />
        </NutanixPageHeader>
      }
    >
      <RunsList />
    </AppShell>
  );
}
