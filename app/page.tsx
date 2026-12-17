"use client";

import { useState } from "react";
import { AppShell } from "@/components/AppShell";
import { ChatPanel } from "@/components/ChatPanel";
import { Wizard } from "@/components/Wizard";
import { NutanixPageHeader, NutanixTopNav } from "@/components/ui/NutanixComponents";

export default function Page() {
  const [mode, setMode] = useState<"chat" | "manual">("chat");

  const navItems = [
    { label: "AI Chatbot", active: mode === "chat", href: "/", onClick: () => setMode("chat") },
    { label: "Configure Manually", active: mode === "manual", href: "/", onClick: () => setMode("manual") },
    { href: "/runs", label: "Runs" },
  ];

  const isChat = mode === "chat";
  return (
    <AppShell
      header={
        isChat ? (
          <NutanixPageHeader>
            <NutanixTopNav items={navItems} />
          </NutanixPageHeader>
        ) : (
          <NutanixPageHeader title="Configure a Qdrant benchmark" description="Ask the AI assistant or configure manually — Powered by Nutanix">
            <NutanixTopNav items={navItems} />
          </NutanixPageHeader>
        )
      }
      mainClassName={isChat ? "landing-main--chat" : undefined}
    >
      {isChat ? <ChatPanel /> : <Wizard />}
    </AppShell>
  );
}
