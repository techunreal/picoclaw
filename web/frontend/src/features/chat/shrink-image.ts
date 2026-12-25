/** The longest side of a smaller copy. Models scale larger pictures down themselves. */
const LONG_SIDES = [2560, 1920, 1280]
const JPEG_QUALITY = 0.85

/** The picture functions of the browser, replaced in tests. */
export interface ImageCodec {
  open: (file: File) => Promise<OpenImage>
}

export interface OpenImage {
  /** As the picture is shown, so after the turn that a phone camera only notes. */
  width: number
  height: number
  draw: (width: number, height: number) => DrawnImage
  close: () => void
}

interface DrawnImage {
  hasTransparency: () => boolean
  encode: (type: string, quality?: number) => Promise<Blob>
}

export interface ShrunkImage {
  file: File
  width: number
  height: number
}

/** Returns a copy that fits into maxBytes, or null when no size does. */
export async function shrinkImage(
  file: File,
  maxBytes: number,
  codec: ImageCodec = browserCodec,
): Promise<ShrunkImage | null> {
  const image = await codec.open(file)
  try {
    const longSide = Math.max(image.width, image.height)
    for (const limit of LONG_SIDES) {
      const scale = Math.min(1, limit / longSide)
      const width = Math.max(1, Math.round(image.width * scale))
      const height = Math.max(1, Math.round(image.height * scale))
      const drawn = image.draw(width, height)
      // JPEG has no transparency and would show it as black.
      const type = drawn.hasTransparency() ? "image/png" : "image/jpeg"
      const blob = await drawn.encode(type, JPEG_QUALITY)
      if (blob.size > maxBytes) continue
      const name =
        file.name.replace(/\.[^.]*$/, "") +
        (type === "image/png" ? ".png" : ".jpg")
      return { file: new File([blob], name, { type }), width, height }
    }
    return null
  } finally {
    image.close()
  }
}

/** A smaller copy would only have the first picture of an animation. */
export async function isAnimated(file: File): Promise<boolean> {
  const start = new Uint8Array(await file.slice(0, 64 * 1024).arrayBuffer())
  const text = new TextDecoder("latin1").decode(start)
  return (
    text.startsWith("GIF8") ||
    (text.startsWith("RIFF") && text.includes("ANIM")) ||
    (text.includes("IHDR") && text.includes("acTL"))
  )
}

const browserCodec: ImageCodec = {
  async open(file) {
    const url = URL.createObjectURL(file)
    const image = new Image()
    try {
      image.src = url
      await image.decode()
    } catch (error) {
      URL.revokeObjectURL(url)
      throw error
    }
    return {
      width: image.naturalWidth,
      height: image.naturalHeight,
      close: () => URL.revokeObjectURL(url),
      draw(width, height) {
        const canvas = document.createElement("canvas")
        canvas.width = width
        canvas.height = height
        const context = canvas.getContext("2d")
        if (!context) throw new Error("This browser cannot draw pictures")
        context.imageSmoothingQuality = "high"
        context.drawImage(image, 0, 0, width, height)
        return {
          hasTransparency() {
            if (file.type === "image/jpeg") return false
            const { data } = context.getImageData(0, 0, width, height)
            for (let index = 3; index < data.length; index += 4) {
              if (data[index] < 255) return true
            }
            return false
          },
          encode: (type, quality) =>
            new Promise((resolve, reject) =>
              canvas.toBlob(
                (blob) => {
                  // Gives the memory back; phones have little of it.
                  canvas.width = 0
                  if (blob) resolve(blob)
                  else reject(new Error("This browser cannot save the picture"))
                },
                type,
                quality,
              ),
            ),
        }
      },
    }
  },
}
