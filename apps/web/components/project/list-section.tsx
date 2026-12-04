import type { ReactNode } from "react";

export function ListSection({ title, empty, children }: { title: string; empty: string; children: ReactNode[] }) {
  return (
    <section className="flex flex-col gap-2">
      <h2 className="text-lg font-medium">{title}</h2>
      {children.length === 0 ? <p className="text-sm text-zinc-500">{empty}</p> : <ul className="flex flex-col">{children}</ul>}
    </section>
  );
}

export function Row({ title, meta, body }: { title: string; meta?: string; body?: string }) {
  return (
    <li className="flex flex-col gap-1 border-b border-zinc-200 py-2 dark:border-zinc-800">
      <div className="flex flex-wrap items-baseline gap-3">
        <span className="flex-1 font-medium">{title}</span>
        {meta && <span className="text-sm text-zinc-600 dark:text-zinc-400">{meta}</span>}
      </div>
      {body && <p className="text-sm text-zinc-600 dark:text-zinc-400">{body}</p>}
    </li>
  );
}
