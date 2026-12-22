// Hides model markup that leaked into assistant text. This mirrors
// pkg/providers/common/leaked_text.go; keep both in step and add new inputs to
// pkg/providers/common/testdata/leaked_text_cases.json, which tests both.

const TOOL_OPEN = "[tool_use:"
const THINK_TAG = /<(\/?)think:[^<>\s]+>/g
const TOOL_NAME = /[ \t\r\n]*[A-Za-z0-9_][A-Za-z0-9_.:/-]*[ \t\r\n]*/y
const TOOL_FIRST_TAG = /<(?:arg_key|\/tool_calls?):([^<>\s]+)>/y
const TOOL_GROUP_CLOSE = /[ \t\r\n]*<\/tool_calls:[^<>\s]+>/y

type SpanKind = "code" | "tool" | "unfinished-tool"

interface Span {
  start: number
  end: number
  kind: SpanKind
}

interface ThinkTag {
  start: number
  end: number
  closing: boolean
}

export function stripLeakedText(text: string): string {
  let clean = text.trim()
  if (!clean.includes("think:") && !clean.includes(TOOL_OPEN)) return clean
  // Removing one leak can put another tag at the edge of the text. Repeat until
  // the result is stable; every pass that changes the text makes it shorter.
  for (;;) {
    const next = stripToolBlocks(stripThinking(clean)).trim()
    if (next === clean) return clean
    clean = next
  }
}

function stripThinking(text: string): string {
  for (;;) {
    let opener: ThinkTag | null = null
    let closer: ThinkTag | null = null
    for (const tag of findThinkTags(text)) {
      if (!tag.closing) {
        opener ??= tag
        continue
      }
      // A closing tag before the first opener belongs to a lone draft, so the
      // last one wins unless a complete block follows.
      closer = tag
      if (opener) break
    }
    if (!closer) return text

    if (opener && opener.start < closer.start) {
      const before = text.slice(0, opener.start)
      const after = text.slice(closer.end)
      text = hasVisibleText(before + after)
        ? before + after
        : before + text.slice(opener.end, closer.start) + after
      continue
    }
    const after = text.slice(closer.end)
    text = hasVisibleText(after) ? after : text.slice(0, closer.start) + after
  }
}

function hasVisibleText(text: string): boolean {
  return stripToolBlocks(text).replace(THINK_TAG, "").trim() !== ""
}

function findThinkTags(text: string): ThinkTag[] {
  const matches = [...text.matchAll(THINK_TAG)]
  if (matches.length === 0) return []
  const hidden = findSpans(text).filter(
    (span) => span.kind !== "unfinished-tool",
  )
  return matches
    .map((match) => ({
      start: match.index,
      end: match.index + match[0].length,
      closing: match[1] !== "",
    }))
    .filter(
      (tag) =>
        !hidden.some(
          (span) => span.start <= tag.start && tag.start < span.end,
        ) && !isQuotedThinkTag(text, tag),
    )
}

// A tag is part of a sentence when it has blanks on both sides and other text on
// the same line in both directions.
function isQuotedThinkTag(text: string, tag: ThinkTag): boolean {
  let before = tag.start
  while (before > 0 && isBlank(text[before - 1])) before -= 1
  let after = tag.end
  while (after < text.length && isBlank(text[after])) after += 1
  if (before === tag.start || after === tag.end) return false
  if (before === 0 || after === text.length) return false
  return !isLineBreak(text[before - 1]) && !isLineBreak(text[after])
}

function isBlank(char: string): boolean {
  return char === " " || char === "\t"
}

function isLineBreak(char: string): boolean {
  return char === "\n" || char === "\r"
}

function stripToolBlocks(text: string): string {
  if (!text.includes(TOOL_OPEN)) return text
  let clean = ""
  let position = 0
  for (const span of findSpans(text)) {
    if (span.kind === "code") continue
    clean += text.slice(position, span.start)
    position = span.end
  }
  return clean + text.slice(position)
}

// Scans from left to right, so markup inside code is never a tool block and
// backticks inside tool arguments never start code.
function findSpans(text: string): Span[] {
  const spans: Span[] = []
  let position = 0
  while (position < text.length) {
    if (text[position] === "`") {
      const { end, closed } = codeSpanEnd(text, position)
      if (closed) spans.push({ start: position, end, kind: "code" })
      position = end
      continue
    }
    if (!text.startsWith(TOOL_OPEN, position)) {
      position += 1
      continue
    }
    const block = parseToolBlock(text, position)
    if (!block) {
      position += TOOL_OPEN.length
      continue
    }
    spans.push({
      start: position,
      end: block.end,
      kind: block.complete ? "tool" : "unfinished-tool",
    })
    position = block.end
  }
  return spans
}

function codeSpanEnd(
  text: string,
  start: number,
): { end: number; closed: boolean } {
  const contentStart = backtickRunEnd(text, start)
  const size = contentStart - start
  const lineStart = text.slice(0, start).lastIndexOf("\n") + 1
  let lineEnd = lineEndAt(text, contentStart)

  if (
    size >= 3 &&
    /^[ \t]*$/.test(text.slice(lineStart, start)) &&
    !text.slice(contentStart, lineEnd).includes("`")
  ) {
    while (lineEnd < text.length) {
      const fence = lineEnd + 1
      lineEnd = lineEndAt(text, fence)
      const match = /^[ \t\r]*(`+)[ \t\r]*$/.exec(text.slice(fence, lineEnd))
      if (match && match[1].length >= size)
        return { end: lineEnd, closed: true }
    }
    return { end: text.length, closed: true }
  }

  let position = contentStart
  while (position < lineEnd) {
    if (text[position] !== "`") {
      position += 1
      continue
    }
    const end = backtickRunEnd(text, position)
    if (end - position === size) return { end, closed: true }
    position = end
  }
  return { end: contentStart, closed: false }
}

function lineEndAt(text: string, position: number): number {
  const index = text.indexOf("\n", position)
  return index < 0 ? text.length : index
}

function backtickRunEnd(text: string, start: number): number {
  let end = start
  while (text[end] === "`") end += 1
  return end
}

function matchAt(pattern: RegExp, text: string, position: number) {
  pattern.lastIndex = position
  return pattern.exec(text)
}

// Returns null for a mere mention such as "[tool_use: ...]". Every tag must
// carry the block's own ID, so a block never extends into a later one.
function parseToolBlock(
  text: string,
  start: number,
): { end: number; complete: boolean } | null {
  const unfinished = (end: number) =>
    end < 0 ? null : { end, complete: false }

  let position = start + TOOL_OPEN.length
  const name = matchAt(TOOL_NAME, text, position)
  if (!name) {
    return text.slice(position).trim() === "" ? unfinished(text.length) : null
  }
  position += name[0].length
  if (position === text.length) return unfinished(text.length)
  const first = matchAt(TOOL_FIRST_TAG, text, position)
  if (!first) {
    return isCutOffTag(text.slice(position)) ? unfinished(text.length) : null
  }

  const id = first[1]
  const keyOpen = `<arg_key:${id}>`
  const keyClose = `</arg_key:${id}>`
  const valueOpen = `<arg_value:${id}>`
  const valueClose = `</arg_value:${id}>`
  const closings = [`</tool_call:${id}>`, `</tool_calls:${id}>`]
  let markupEnd = -1

  for (;;) {
    while (/[ \t\r\n]/.test(text.charAt(position))) position += 1
    const closing = closings.find((tag) => text.startsWith(tag, position))
    if (closing) {
      const end = position + closing.length
      const group = matchAt(TOOL_GROUP_CLOSE, text, end)
      return { end: end + (group ? group[0].length : 0), complete: true }
    }
    if (text.startsWith(keyOpen, position)) {
      const bodyStart = position + keyOpen.length
      const end = text.indexOf(keyClose, bodyStart)
      if (end < 0) {
        const cutOff = !/[ \t\r\n]/.test(text.slice(bodyStart))
        return unfinished(cutOff ? text.length : markupEnd)
      }
      position = end + keyClose.length
      markupEnd = position
      continue
    }
    if (text.startsWith(valueOpen, position)) {
      const end = text.indexOf(valueClose, position + valueOpen.length)
      if (end < 0) return unfinished(text.length)
      position = end + valueClose.length
      markupEnd = position
      continue
    }

    const rest = text.slice(position)
    if (rest === "" || isCutOffTag(rest)) return unfinished(text.length)
    // Unknown text inside the block: continue at its next own tag, but only when
    // the block is closed before another one opens.
    const nextBlock = rest.indexOf(TOOL_OPEN)
    const own = nextBlock < 0 ? rest : rest.slice(0, nextBlock)
    if (firstIndex(own, closings) < 0) return unfinished(markupEnd)
    position += firstIndex(own, [...closings, keyOpen, valueOpen])
  }
}

function isCutOffTag(rest: string): boolean {
  return rest.startsWith("<") && !/[> \t\r\n]/.test(rest)
}

function firstIndex(text: string, values: string[]): number {
  const indexes = values
    .map((value) => text.indexOf(value))
    .filter((index) => index >= 0)
  return indexes.length > 0 ? Math.min(...indexes) : -1
}
