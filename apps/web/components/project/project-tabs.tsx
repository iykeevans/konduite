"use client";

import Link from "next/link";
import { usePathname } from "next/navigation";

const tabs = [
  { slug: "", label: "Overview" },
  { slug: "agents", label: "Agents" },
  { slug: "conversations", label: "Conversations" },
  { slug: "tasks", label: "Tasks" },
  { slug: "blockers", label: "Blockers" },
  { slug: "decisions", label: "Decisions" },
  { slug: "activity", label: "Activity" },
];

export function ProjectTabs({ basePath }: { basePath: string }) {
  const pathname = usePathname();
  return (
    <nav aria-label="Project sections" className="flex flex-wrap gap-1 border-b border-zinc-200 dark:border-zinc-800">
      {tabs.map((t) => {
        const href = t.slug ? `${basePath}/${t.slug}` : basePath;
        const active = pathname === href;
        return (
          <Link
            key={t.slug}
            href={href}
            aria-current={active ? "page" : undefined}
            className={`px-3 py-2 text-sm ${active ? "border-b-2 border-foreground font-medium" : "text-zinc-600 dark:text-zinc-400"}`}
          >
            {t.label}
          </Link>
        );
      })}
    </nav>
  );
}
