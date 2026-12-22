interface ModelStreaming {
  enabled?: boolean
}

/** Streaming is on unless it was switched off explicitly, as in the gateway. */
export function isModelStreamingEnabled(streaming?: ModelStreaming): boolean {
  return streaming?.enabled !== false
}

/** Always explicit: a missing value would mean "on" or "keep what is stored". */
export function modelStreamingPayload(enabled: boolean): ModelStreaming {
  return { enabled }
}
