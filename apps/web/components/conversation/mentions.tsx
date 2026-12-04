import type { ReactNode } from "react";

// Highlights @handles. It is display only: a mention grants nothing and
// message text is untrusted, so it is rendered as text, never as markup.
export function renderWithMentions(text: string): ReactNode[] {
  return text.split(/(@[\w.-]+)/g).map((part, i) =>
    part.startsWith("@") && part.length > 1 ? (
      <span key={i} className="rounded bg-blue-100 px-1 text-blue-800 dark:bg-blue-900 dark:text-blue-100">
        {part}
      </span>
    ) : (
      part
    ),
  );
}
