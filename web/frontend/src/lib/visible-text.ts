/**
 * Shows characters that would otherwise be invisible or change how the text around them
 * looks, such as marks for the writing direction. With them, a command could look like
 * another one. Line breaks and tabs stay.
 */
export function visibleText(text: string): string {
  return text
    .replace(/\r\n/g, "\n")
    .replace(
      /[\p{Cc}\p{Cf}\p{Zl}\p{Zp}\p{Co}\u115f\u1160\u3164\uffa0\u2800]|[^\S \n\t]/gu,
      (char) =>
        char === "\n" || char === "\t"
          ? char
          : `[U+${char.codePointAt(0)?.toString(16).toUpperCase().padStart(4, "0")}]`,
    )
}
