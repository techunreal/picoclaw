import { createFileRoute } from "@tanstack/react-router"

import { MemoryPage } from "@/components/agent/memory/memory-page"

export const Route = createFileRoute("/agent/files")({
  validateSearch: (
    search: Record<string, unknown>,
  ): { agent?: string; file?: string } => ({
    agent:
      typeof search.agent === "string" && search.agent.trim() !== ""
        ? search.agent.trim()
        : undefined,
    // Opens the history of this file.
    file:
      typeof search.file === "string" && search.file !== ""
        ? search.file
        : undefined,
  }),
  component: AgentFilesRoute,
})

function AgentFilesRoute() {
  const { agent, file } = Route.useSearch()
  return <MemoryPage agentId={agent} historyOf={file} />
}
