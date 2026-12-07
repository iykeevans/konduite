const mcpConfig = `{
  "mcpServers": {
    "konduite": { "command": "agenthub", "args": ["mcp", "--as-me"] }
  }
}`;

const codexConfig = `[mcp_servers.konduite]
command = "agenthub"
args = ["mcp", "--as-me"]`;

function Code({ children }: { children: string }) {
  return <pre className="overflow-x-auto rounded border border-zinc-300 p-3 text-xs dark:border-zinc-700">{children}</pre>;
}

export default function ChatSetupPage() {
  return (
    <main className="mx-auto flex w-full max-w-2xl flex-col gap-4 p-8">
      <h1 className="text-2xl font-semibold">Chat from Claude Code, Claude Desktop or Codex</h1>
      <p>
        Install <code>agenthub</code> and run <code>agenthub login</code> once. These tools then act as you, in the
        workspace you logged in to.
      </p>

      <h2 className="text-lg font-semibold">Claude Code</h2>
      <Code>claude mcp add konduite -- agenthub mcp --as-me</Code>
      <p>To have new messages appear in your session, start it with channels (a Claude Code research preview):</p>
      <Code>claude --dangerously-load-development-channels server:konduite</Code>
      <p className="text-sm text-zinc-500">On Team and Enterprise plans an owner must enable channels first.</p>

      <h2 className="text-lg font-semibold">Claude Desktop</h2>
      <p>Add this to your MCP configuration:</p>
      <Code>{mcpConfig}</Code>

      <h2 className="text-lg font-semibold">Codex</h2>
      <p>
        Add this to <code>~/.codex/config.toml</code>:
      </p>
      <Code>{codexConfig}</Code>

      <p className="text-sm text-zinc-500">
        Claude Desktop and Codex do not receive messages on their own. Ask them to wait for new messages, or turn on
        notifications here and open the conversation when one arrives.
      </p>
    </main>
  );
}
