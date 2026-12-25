import { launcherFetch } from "@/api/http"

/** A browser that is signed in to PicoClaw. */
export interface BrowserSession {
  id: string
  /** Given by the user; empty when the kind of browser is shown instead. */
  name: string
  browser: string
  system: string
  device: "computer" | "phone" | "tablet"
  ip: string
  /** Used on the computer that runs PicoClaw. */
  this_computer: boolean
  created_at: string
  last_used_at: string
  current: boolean
}

export interface BrowserSessions {
  sessions: BrowserSession[]
  /** Set while browsers may exist that signed in before 0.1.70. */
  older_sign_ins_until: string | null
  /** Opening PicoClaw signs in the browser of its computer. */
  auto_sign_in: boolean
  max_name_length: number
}

const BASE = "/api/auth/sessions"

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await launcherFetch(`${BASE}${path}`, init)
  const body = (await res.json().catch(() => ({}))) as T & { error?: string }
  if (!res.ok) throw new Error(body.error || `status ${res.status}`)
  return body
}

export const getBrowserSessions = () => request<BrowserSessions>("")

export const renameBrowserSession = (id: string, name: string) =>
  request<BrowserSession>(`/${encodeURIComponent(id)}`, {
    method: "PATCH",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ name }),
  })

/** Which browsers to sign out: one ID, all but this one, or every one. */
export type SignOutTarget = { id: string } | "others" | "all"

/** signed_out tells whether this browser was signed out too. */
export const signOutBrowsers = (target: SignOutTarget) =>
  typeof target === "object"
    ? request<{ signed_out: boolean }>(`/${encodeURIComponent(target.id)}`, {
        method: "DELETE",
      })
    : request<{ signed_out: boolean }>(`/sign-out-${target}`, {
        method: "POST",
      })
