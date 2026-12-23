import assert from "node:assert/strict"
import { test } from "node:test"

import * as utils from "../src/components/agent/agents/bundle-import-utils.ts"

const preview = (values) => ({
  all_tools: false,
  tools: [],
  command_tools: [],
  default_tools: [],
  allow_agents: [],
  default_allow_agents: [],
  ...values,
})

test("command tools and the main agent start switched off", () => {
  const bundle = preview({
    tools: ["cron", "exec", "read_file"],
    command_tools: ["cron", "exec"],
    default_tools: ["read_file"],
    allow_agents: [
      { id: "main", exists: true, main: true, runs_commands: true },
      { id: "beta", exists: true, name: "My Beta" },
    ],
    default_allow_agents: ["beta"],
  })
  const choice = utils.initialBundleChoice(bundle)
  assert.deepEqual(choice, {
    allTools: false,
    tools: ["read_file"],
    allowAgents: ["beta"],
  })
  assert.deepEqual(utils.bundleRequests(bundle), {
    allTools: false,
    commandTools: ["cron", "exec"],
    allAgents: false,
    mainAgent: true,
  })
  assert.deepEqual(utils.bundleGrants(bundle, choice), {
    allTools: false,
    commandTools: [],
    agents: [],
  })
})

test("the selection says what it would allow", () => {
  const bundle = preview({
    tools: ["cron", "read_file"],
    command_tools: ["cron"],
    default_tools: ["read_file"],
    allow_agents: [{ id: "*", exists: true, all: true, runs_commands: true }],
  })
  const choice = utils.initialBundleChoice(bundle)
  choice.tools = utils.toggleItem(choice.tools, "cron", true)
  choice.allowAgents = utils.toggleItem(choice.allowAgents, "*", true)
  assert.deepEqual(utils.bundleGrants(bundle, choice), {
    allTools: false,
    commandTools: ["cron"],
    agents: ["*"],
  })
  assert.deepEqual(utils.toggleItem(choice.tools, "cron", false), ["read_file"])
})

test("a bundle without a tools list starts with the safe tools", () => {
  const bundle = preview({
    all_tools: true,
    command_tools: ["cron", "exec"],
    default_tools: ["read_file"],
  })
  const choice = utils.initialBundleChoice(bundle)
  assert.equal(choice.allTools, false)
  assert.equal(utils.bundleRequests(bundle).allTools, true)
  assert.equal(
    utils.bundleGrants(bundle, { ...choice, allTools: true }).allTools,
    true,
  )
})
