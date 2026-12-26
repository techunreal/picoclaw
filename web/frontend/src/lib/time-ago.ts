import dayjs from "dayjs"

// Every time that the page shows comes from the computer that runs PicoClaw. A phone's own
// clock can be minutes off, so the time since then is counted with PicoClaw's clock.
let known: { server: number; at: number } | null = null

/** Takes the clock from an answer of PicoClaw. Its Date header has whole seconds. */
export function noteServerTime(headers: Headers) {
  // Only files have this header; the browser may have kept such an answer for a while.
  if (headers.has("last-modified")) return
  const server = Date.parse(headers.get("date") ?? "")
  if (Number.isFinite(server)) known = { server, at: performance.now() }
}

/**
 * performance.now() goes on evenly when the clock of the device is changed. It can stand
 * still while a phone sleeps; the next answer corrects that.
 */
const serverNow = () =>
  known ? known.server + performance.now() - known.at : Date.now()

/** How long ago something was, such as "5 minutes ago". Never a time in the future. */
export function timeAgo(time: string): string {
  const now = dayjs(serverNow())
  const then = dayjs(time)
  return (then.isAfter(now) ? now : then).from(now)
}
