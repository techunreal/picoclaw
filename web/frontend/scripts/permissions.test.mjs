import assert from "node:assert/strict"
import { readFileSync } from "node:fs"
import { test } from "node:test"

import {
  extraKinds,
  holdsUpChat,
  isQuestionOf,
  pageTitle,
  questionToShow,
  webChatOf,
} from "../src/features/permissions/questions.ts"
import { visibleText } from "../src/lib/visible-text.ts"

const read = (path) => readFileSync(new URL(path, import.meta.url), "utf-8")
const { permissions: text } = JSON.parse(read("../src/i18n/locales/en.json"))
const question = (id, more = {}) => ({
  id,
  kind: "commands",
  channel: "pico",
  chat_id: "pico:a",
  ...more,
})

test("the title says how many questions wait", () => {
  assert.equal(pageTitle(0), "PicoClaw")
  assert.equal(pageTitle(1), "(1) PicoClaw")
})

test("the oldest question that was not put off is shown", () => {
  const all = [question("1"), question("2")]
  assert.equal(questionToShow(all, new Set())?.id, "1")
  assert.equal(questionToShow(all, new Set(["1"]))?.id, "2")
  assert.equal(questionToShow(all, new Set(["1", "2"])), undefined)
  // Answered on another device: it is gone from the list.
  assert.equal(questionToShow([], new Set()), undefined)
})

test("a question belongs to its chat", () => {
  assert.ok(isQuestionOf(question("1"), "a"))
  assert.ok(!isQuestionOf(question("1"), "b"))
  assert.ok(!isQuestionOf(question("1", { channel: "telegram" }), "a"))
  assert.ok(holdsUpChat(question("1"), "a"))
  assert.ok(!holdsUpChat(question("1", { background: true }), "a"))
  assert.equal(webChatOf(question("1")), "a")
  assert.equal(webChatOf(question("1", { channel: "telegram" })), null)
  // Only the page that opened an incognito chat shows it.
  assert.equal(webChatOf(question("1", { incognito: true })), null)
})

test("other kinds are offered without the kind of the question", () => {
  assert.ok(!extraKinds(question("1"), "normal").includes("commands"))
  assert.ok(!extraKinds(question("1"), "normal").includes("files"))
  assert.ok(extraKinds(question("1"), "restricted").includes("files"))
  for (const kind of extraKinds(question("1", { kind: "x" }), "restricted"))
    assert.ok(text.kind[kind], kind)
})

test("text that hides or turns around a command becomes visible", () => {
  assert.equal(visibleText("echo ş 'ı' 日本\n\tx"), "echo ş 'ı' 日本\n\tx")
  assert.equal(visibleText("a\r\nb"), "a\nb")
  assert.equal(visibleText("a\rb"), "a[U+000D]b")
  assert.equal(
    visibleText("a\u202eb\u200bc\u00a0d"),
    "a[U+202E]b[U+200B]c[U+00A0]d",
  )
  assert.equal(visibleText("a\u001b[2K"), "a[U+001B][2K")
})

test("every action and field of the gateway has a text", () => {
  const source = read("../../../pkg/agent/permission_action.go")
  const actions = [...source.matchAll(/name: "(\w+)"/g)].map((m) => m[1])
  actions.push(
    ...[...source.matchAll(/a\.name = [^\n]*"(\w+)"\n/g)].map((m) => m[1]),
    ...["add", "update", "remove", "enable", "disable"].map((w) => `task_${w}`),
    ...["message", "reaction"],
  )
  assert.ok(actions.length > 12)
  for (const action of actions)
    if (action !== "task_") assert.ok(text.action[action], `action ${action}`)
  const fields = [...source.matchAll(/a\.add\("(\w+)"/g)].map((m) => m[1])
  assert.ok(fields.length > 20)
  for (const field of fields) assert.ok(text.field[field], `field ${field}`)
})

test("the window has no default button and the agreed order", () => {
  const source = read("../src/components/permissions/question-window.tsx")
  assert.match(
    source,
    /onOpenAutoFocus=\{\(event\) => \{\s*event\.preventDefault/,
  )
  const places = ["once", "answer", "chat", "deny"].map((word) =>
    source.indexOf(`{t("permissions.${word}")}`),
  )
  assert.ok(places.every((place) => place > 0))
  assert.deepEqual(
    [...places].sort((a, b) => a - b),
    places,
  )
})

test("the kinds of a scheduled task are those of the gateway", () => {
  const source = read("../../../pkg/permission/permission.go")
  const kinds = Object.fromEntries(
    [...source.matchAll(/^\t(\w+) +Kind = "(\w+)"/gm)].map((m) => [m[1], m[2]]),
  )
  const names = /JobKinds = \[\]Kind\{([^}]+)\}/.exec(source)[1].split(", ")
  const page = read("../src/api/cron.ts")
  const listed = /JOB_KINDS: PermissionKind\[\] = \[([^\]]+)\]/.exec(page)[1]
  assert.deepEqual(
    [...listed.matchAll(/"(\w+)"/g)].map((m) => m[1]),
    names.map((name) => kinds[name]),
  )
})

test("a website question names a device at home and this computer", () => {
  const { browserApproval, pages } = JSON.parse(
    read("../src/i18n/locales/en.json"),
  )
  assert.match(browserApproval.title_network, /home network/)
  assert.match(browserApproval.description_network, /{{domain}}.*in your home/)
  assert.match(
    browserApproval.description_computer,
    /{{domain}}.*PicoClaw runs/,
  )
  const source = read("../src/components/permissions/question-window.tsx")
  // The scope is a part of the action: website, website_network, website_computer.
  assert.ok(source.includes("browserApproval.title${scope}"))
  assert.ok(source.includes("browserApproval.description${scope}"))
  assert.doesNotMatch(JSON.stringify(pages.agent.tools.browser), /recommended/)
})
