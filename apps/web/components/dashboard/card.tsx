import type { ReactNode } from "react";

export function Card({ title, count, children }: { title: string; count?: number; children: ReactNode }) {
  return (
    <section className="flex flex-col gap-3 rounded-lg border border-zinc-200 p-4 dark:border-zinc-800">
      <h2 className="flex items-baseline justify-between text-lg font-semibold">
        {title}
        {count !== undefined && <span className="text-sm font-normal text-zinc-500">{count}</span>}
      </h2>
      {children}
    </section>
  );
}

export function Empty({ children }: { children: ReactNode }) {
  return <p className="text-sm text-zinc-500">{children}</p>;
}
