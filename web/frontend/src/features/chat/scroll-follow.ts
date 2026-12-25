export type ScrollElement = Pick<
  HTMLElement,
  "scrollTop" | "scrollHeight" | "clientHeight"
>

// This close to the end counts as the end when the user scrolls down to it.
const END_DISTANCE = 10
// The browser moves the page this soon after a wheel, key or touch event.
const GESTURE_MS = 200
// How long a pressed scroll bar that does not move keeps the page still.
const HOLD_MS = 1000

/**
 * Decides whether the chat stays at its end while the content changes.
 *
 * Only the user can stop it, by scrolling up. The scroll events of the page's
 * own movements arrive late: more content may have come by then, so the
 * distance to the end alone does not tell who moved the page.
 */
export class ScrollFollower {
  private element: ScrollElement | null = null
  private following = true
  private lastTop = 0
  private lastHeight = 0
  private lastClientHeight = 0
  private holding = false
  private gestureUntil = 0
  private pausedUntil = 0
  private timer: ReturnType<typeof setTimeout> | undefined
  private readonly onChange: () => void

  constructor(onChange: () => void = () => {}) {
    this.onChange = onChange
  }

  attach(element: ScrollElement) {
    this.element = element
    this.remember()
  }

  detach() {
    clearTimeout(this.timer)
    this.element = null
  }

  isFollowing() {
    return this.following
  }

  /** The user did something that may scroll the page up. */
  userGesture() {
    this.gestureUntil = Date.now() + GESTURE_MS
    this.pause(GESTURE_MS)
  }

  /** The user pressed the scroll bar, or put a finger or button on the page. */
  holdStart(onScrollBar: boolean) {
    this.holding = true
    if (onScrollBar) this.pause(HOLD_MS)
  }

  holdEnd() {
    if (!this.holding) return
    this.holding = false
    this.gestureUntil = Date.now() + GESTURE_MS
  }

  handleScroll() {
    const element = this.element
    if (!element) return
    const distance =
      element.scrollHeight - element.scrollTop - element.clientHeight
    const movedUp = element.scrollTop < this.lastTop - 0.5
    const movedDown = element.scrollTop > this.lastTop + 0.5
    // When the content gets smaller the browser itself moves the page up.
    const sameSize =
      element.scrollHeight === this.lastHeight &&
      element.clientHeight === this.lastClientHeight
    const byUser = this.holding || Date.now() < this.gestureUntil

    if (this.following) {
      if (movedUp && distance > 0.5 && (sameSize || byUser)) {
        this.setFollowing(false)
      }
    } else if (distance <= 1 || (movedDown && distance <= END_DISTANCE)) {
      this.setFollowing(true)
    }
    this.remember()
    this.onChange()
  }

  /** The content or the visible area has another size now. */
  handleResize() {
    if (this.following && Date.now() >= this.pausedUntil) this.moveToEnd()
    this.remember()
    this.onChange()
  }

  /** Goes to the end and stays there, wherever the page is. */
  follow() {
    this.gestureUntil = 0
    this.setFollowing(true)
    this.moveToEnd()
    this.remember()
    this.onChange()
  }

  private pause(duration: number) {
    if (!this.following) return
    this.pausedUntil = Date.now() + duration
    clearTimeout(this.timer)
    this.timer = setTimeout(() => this.handleResize(), duration)
  }

  private setFollowing(following: boolean) {
    this.following = following
    this.pausedUntil = 0
    clearTimeout(this.timer)
  }

  private moveToEnd() {
    if (this.element) this.element.scrollTop = this.element.scrollHeight
  }

  private remember() {
    if (!this.element) return
    this.lastTop = this.element.scrollTop
    this.lastHeight = this.element.scrollHeight
    this.lastClientHeight = this.element.clientHeight
  }
}
