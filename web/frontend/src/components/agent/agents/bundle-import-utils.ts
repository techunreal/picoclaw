import type {
  AgentBundleChoice,
  AgentBundlePreview,
  AgentBundleTarget,
} from "@/api/agents"

export function initialBundleChoice(
  preview: AgentBundlePreview,
): AgentBundleChoice {
  return {
    allTools: false,
    tools: [...preview.default_tools],
    allowAgents: [...preview.default_allow_agents],
  }
}

export function toggleItem(
  list: string[],
  item: string,
  on: boolean,
): string[] {
  if (!on) return list.filter((entry) => entry !== item)
  return list.includes(item) ? list : [...list, item]
}

/** What a bundle asks for that can harm the computer, whatever is selected. */
export function bundleRequests(preview: AgentBundlePreview) {
  const targets = preview.allow_agents
  return {
    allTools: preview.all_tools,
    commandTools: preview.all_tools ? [] : preview.command_tools,
    allAgents: targets.some((target) => target.all),
    mainAgent: targets.some((target) => target.main && target.exists),
  }
}

/** What the current selection would allow. */
export function bundleGrants(
  preview: AgentBundlePreview,
  choice: AgentBundleChoice,
) {
  const agents: AgentBundleTarget[] = preview.allow_agents.filter(
    (target) => target.runs_commands && choice.allowAgents.includes(target.id),
  )
  return {
    allTools: choice.allTools,
    commandTools: choice.allTools
      ? []
      : choice.tools.filter((name) => preview.command_tools.includes(name)),
    agents: agents.map((target) => target.id),
  }
}
