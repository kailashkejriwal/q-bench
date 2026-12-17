import type { Metadata } from "next";
import "./globals.css";

export const metadata: Metadata = {
  title: "Qdrant Benchmark Configuration",
  description: "Configure and launch a Qdrant benchmark run.",
};

export default function RootLayout({ children }: { children: React.ReactNode }) {
  return (
    <html lang="en">
      <body>{children}</body>
    </html>
  );
}
