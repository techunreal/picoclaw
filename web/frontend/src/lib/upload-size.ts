/**
 * Returns a message when the files are larger than the server accepts. The server
 * checks this too, but it closes the connection while the browser is still sending,
 * and the browser then hides the reason.
 */
export function uploadSizeError(
  files: { size: number }[],
  limitMB: number,
): string | null {
  const total = files.reduce((sum, file) => sum + file.size, 0)
  if (total <= limitMB * 1024 * 1024) return null
  return `This upload is too large (${Math.ceil(total / 1024 / 1024)} MB). The limit is ${limitMB} MB.`
}
