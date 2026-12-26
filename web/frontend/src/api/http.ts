import { isLauncherAuthPathname } from "@/lib/launcher-login-path"
import { noteServerTime } from "@/lib/time-ago"

function isLauncherAuthPath(): boolean {
  if (typeof globalThis.location === "undefined") {
    return false
  }
  if (isLauncherAuthPathname(globalThis.location.pathname || "/")) {
    return true
  }
  try {
    return isLauncherAuthPathname(
      new URL(globalThis.location.href).pathname || "/",
    )
  } catch {
    return false
  }
}

let leaving = false

/**
 * Same-origin fetch that sends cookies; redirects to launcher login on 401 JSON responses.
 * Skips redirect while already on an auth page (login or setup) to avoid reload loops.
 */
export async function launcherFetch(
  input: RequestInfo | URL,
  init?: RequestInit,
): Promise<Response> {
  const res = await fetch(input, {
    credentials: "same-origin",
    ...init,
  })
  noteServerTime(res.headers)
  if (res.status === 401) {
    const ct = res.headers.get("content-type") || ""
    if (
      ct.includes("application/json") &&
      typeof globalThis.location !== "undefined" &&
      !isLauncherAuthPath()
    ) {
      if (!leaving) globalThis.location.assign("/launcher-login")
      leaving = true
      // The page goes away. An answer would only make every caller show an error.
      return new Promise(() => {})
    }
  }
  if (res.status === 403 && res.headers.has("x-picoclaw-refused")) {
    void showRefusal(res.clone())
  }
  return res
}

/** Not every caller shows the text of an error, and this one needs the user. */
async function showRefusal(res: Response) {
  const body = (await res.json().catch(() => null)) as { error?: string } | null
  if (body?.error) showAddressProblem(body.error)
}

let addressProblemHandler: ((message: string) => void) | null = null

/** The page decides how it shows that the launcher refuses its address. */
export function onAddressProblem(handler: (message: string) => void) {
  addressProblemHandler = handler
}

export function showAddressProblem(message: string) {
  addressProblemHandler?.(message)
}
