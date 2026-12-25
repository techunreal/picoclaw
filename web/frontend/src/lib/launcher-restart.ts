import type { TFunction } from "i18next"
import { toast } from "sonner"

import { type LauncherRestartStarted, restartLauncher } from "@/api/system"

export type RestartOutcome =
  | { type: "done"; url: string }
  | { type: "failed"; error: string }
  | {
      type: "unreachable"
      reason: "network-off" | "blocked" | "timeout"
      localUrl: string
    }

export interface RestartPage {
  location: Pick<Location, "href" | "protocol" | "hostname" | "port" | "origin">
  fetch: typeof fetch
  now: () => number
  sleep: (ms: number) => Promise<void>
}

const STATUS_PATH = "/api/system/launcher/restart"
const POLL_MS = 1000
const REQUEST_TIMEOUT_MS = 5000
const DEADLINE_MS = 120_000
// Long enough for the old launcher to come back when the new one fails.
const NETWORK_OFF_DEADLINE_MS = 40_000

export function isLoopbackHostname(hostname: string): boolean {
  const host = hostname.replace(/^\[|\]$/g, "").toLowerCase()
  return (
    host === "localhost" ||
    host.endsWith(".localhost") ||
    host === "::1" ||
    /^127(\.\d{1,3}){3}$/.test(host)
  )
}

/**
 * Waits until the new launcher answers. The old one comes back when the new one
 * fails, and a phone can lose access for good, so every case has an end.
 */
export async function followLauncherRestart(
  started: LauncherRestartStarted,
  page: RestartPage,
): Promise<RestartOutcome> {
  const { location } = page
  const pagePort =
    Number(location.port) || (location.protocol === "https:" ? 443 : 80)
  // Behind a reverse proxy the address in the browser stays the same.
  const direct = pagePort === started.current_port
  const moved = direct && started.port !== started.current_port
  const newOrigin = `${location.protocol}//${location.hostname}:${started.port}`
  const networkOff =
    direct &&
    started.this_computer_only &&
    !isLoopbackHostname(location.hostname)
  const localUrl = `http://localhost:${started.port}`

  const request = async (url: string, options: RequestInit = {}) => {
    try {
      return await page.fetch(url, {
        cache: "no-store",
        signal: AbortSignal.timeout(REQUEST_TIMEOUT_MS),
        ...options,
      })
    } catch {
      return null
    }
  }

  const deadline =
    page.now() + (networkOff ? NETWORK_OFF_DEADLINE_MS : DEADLINE_MS)
  while (page.now() < deadline) {
    await page.sleep(POLL_MS)

    const answer = await request(STATUS_PATH, { credentials: "same-origin" })
    if (answer?.status === 403) {
      return { type: "unreachable", reason: "blocked", localUrl }
    }
    // The new launcher can ask for the password again.
    if (answer?.status === 401) return { type: "done", url: location.href }
    if (answer?.ok) {
      const status = (await answer.json().catch(() => null)) as {
        instance?: string
        restarting?: boolean
        error?: string
      } | null
      if (status?.instance && status.instance !== started.instance) {
        return { type: "done", url: location.href }
      }
      if (status?.instance && !status.restarting && status.error) {
        return { type: "failed", error: status.error }
      }
    }

    // Another port is another origin: its answer cannot be read, only noticed.
    if (moved) {
      const there = await request(`${newOrigin}/api/auth/status`, {
        mode: "no-cors",
        credentials: "omit",
      })
      if (there) {
        return {
          type: "done",
          url: location.href.replace(location.origin, newOrigin),
        }
      }
    }
  }
  return {
    type: "unreachable",
    reason: networkOff ? "network-off" : "timeout",
    localUrl,
  }
}

function unreachableText(
  t: TFunction,
  outcome: Extract<RestartOutcome, { type: "unreachable" }>,
): string {
  const url = outcome.localUrl
  switch (outcome.reason) {
    case "network-off":
      return t("pages.config.launcher_restart_network_off", { url })
    case "blocked":
      return t("pages.config.launcher_restart_blocked", { url })
    default:
      return t("pages.config.launcher_restart_timeout", { url })
  }
}

/** Restarts the launcher and opens the page again as soon as it answers. */
export async function restartLauncherAndFollow(t: TFunction): Promise<void> {
  const id = "launcher-restart"
  toast.loading(t("pages.config.launcher_restarting"), {
    id,
    duration: Infinity,
  })
  const fail = (title: string, description: string) =>
    toast.error(title, {
      id,
      description,
      duration: Infinity,
      closeButton: true,
    })

  let started: LauncherRestartStarted
  try {
    started = await restartLauncher()
  } catch (error) {
    fail(
      t("pages.config.launcher_restart_error"),
      error instanceof Error ? error.message : "",
    )
    return
  }

  const outcome = await followLauncherRestart(started, {
    location: window.location,
    fetch: window.fetch.bind(window),
    now: () => Date.now(),
    sleep: (ms) => new Promise((resolve) => window.setTimeout(resolve, ms)),
  })
  switch (outcome.type) {
    case "done":
      if (outcome.url === window.location.href) window.location.reload()
      else window.location.assign(outcome.url)
      return
    case "failed":
      fail(
        t("pages.config.launcher_restart_error"),
        t("pages.config.launcher_restart_kept", { error: outcome.error }),
      )
      return
    case "unreachable":
      fail(
        t("pages.config.launcher_restart_unreachable"),
        unreachableText(t, outcome),
      )
  }
}
