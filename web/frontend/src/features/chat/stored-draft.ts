// Keeps what was written while a phone closes the page and loads it again, for example
// because its camera needs the memory. The storage belongs to the browser tab. Files are
// too large and too private for it, so only their names are kept, to tell the user.

const DRAFT_KEY = "picoclaw:chat-draft"
const CHOOSING_KEY = "picoclaw:choosing-file"

export interface StoredDraft {
  input: string
  files: string[]
}

// Browsers can refuse the storage. The draft then lives as long as the page.
function withStorage<T>(action: (storage: Storage) => T, fallback: T): T {
  try {
    return globalThis.sessionStorage ? action(sessionStorage) : fallback
  } catch {
    return fallback
  }
}

export function writeStoredDraft({ input, files }: StoredDraft) {
  withStorage((storage) => {
    if (input === "" && files.length === 0) storage.removeItem(DRAFT_KEY)
    else storage.setItem(DRAFT_KEY, JSON.stringify({ input, files }))
  }, undefined)
}

export function readStoredDraft(): StoredDraft {
  return withStorage(
    (storage) => {
      const stored = JSON.parse(storage.getItem(DRAFT_KEY) ?? "{}")
      return {
        input: typeof stored.input === "string" ? stored.input : "",
        files: Array.isArray(stored.files) ? stored.files.map(String) : [],
      }
    },
    { input: "", files: [] },
  )
}

/** Remembers that the camera or the file window is open. */
export function setChoosingFile(choosing: boolean) {
  withStorage((storage) => {
    if (choosing) storage.setItem(CHOOSING_KEY, "1")
    else storage.removeItem(CHOOSING_KEY)
  }, undefined)
}

export function wasChoosingFile(): boolean {
  return withStorage((storage) => storage.getItem(CHOOSING_KEY) !== null, false)
}

/** Whoever uses this browser after signing out must not find the text. */
export function forgetStoredDraft() {
  withStorage((storage) => {
    storage.removeItem(DRAFT_KEY)
    storage.removeItem(CHOOSING_KEY)
  }, undefined)
}
