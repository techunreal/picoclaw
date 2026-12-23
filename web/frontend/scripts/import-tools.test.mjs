import assert from "node:assert/strict"
import { test } from "node:test"

import {
  defaultImportToolSelection,
  toolChanges,
} from "../src/components/agent/agents/agent-form-utils.ts"

test("a profile does not switch shell commands on by itself", () => {
  const enabled = ["read_file", "exec", "cron", "browser"]
  assert.deepEqual(
    defaultImportToolSelection(["read_file", "exec", "cron"], true, enabled),
    ["read_file"],
  )
})

test("changes to the tools of an existing agent are listed", () => {
  const current = { all_tools: false, tools: ["message", "read_file"] }
  assert.deepEqual(toolChanges(current, ["read_file", "exec"]), {
    changed: true,
    added: ["exec"],
    removed: ["message"],
  })
  assert.equal(toolChanges(current, ["read_file", "message"]).changed, false)
  assert.equal(toolChanges({ all_tools: true }, ["read_file"]).changed, true)
})
