export type ScrollElement = Pick<
  HTMLElement,
  "scrollTop" | "scrollHeight" | "clientHeight"
>

type BoxChange = {
  /** How much taller the box is than before. */
  growth: number
  /** How far its header moved down on the screen. */
  shift: number
}

// This close to the end counts as the end when the user scrolls down to it.
const END_DISTANCE = 10
// The button to the end shows from this distance on.
const BUTTON_DISTANCE = 100
// The browser moves the page this soon after a wheel, key or touch event.
const GESTURE_MS = 200
// The way down to the end after such an event may take this long.
const WAY_DOWN_MS = 1000
const GLIDE_MS = 300
// How long a pressed scroll bar that does not move keeps the page still.
const HOLD_MS = 1000

/**
 * Decides whether the chat stays at its end while the content changes.
 *
 * Only the user can stop it, by scrolling up or by opening a box, which then
 * stays where it was clicked. The scroll events of the page's
 * own movements arrive late: more content may have come by then, so the
 * distance to the end alone does not tell who moved the page.
 */
export class ScrollFollower {
  private element: ScrollElement | null = null
  private following = true
  private lastTop = 0
  private lastHeight = 0
  private lastClientHeight = 0
  private distance = 0
  private glide: { start: number; from: number } | null = null
  private wayDown = { until: 0, end: 0 }
  private toggled: (() => BoxChange) | null = null
  private stoppedByBox = false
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
    this.glide = null
    clearTimeout(this.timer)
    this.element = null
  }

  isFollowing() {
    return this.following
  }

  /**
   * The user is well above the end, or anywhere above it because of a box, and
   * the page does not go there itself.
   */
  isButtonVisible() {
    const needed = this.stoppedByBox ? END_DISTANCE : BUTTON_DISTANCE
    return !this.following && this.distance >= needed
  }

  /** The user did something that may scroll the page. */
  userGesture(direction: "up" | "down") {
    if (direction === "down") {
      // An answer may move the end away before the page gets there.
      const end = this.element?.scrollHeight ?? 0
      this.wayDown = { until: Date.now() + WAY_DOWN_MS, end }
      return
    }
    if (this.glide) this.setFollowing(false)
    this.gestureUntil = Date.now() + GESTURE_MS
    this.pause(GESTURE_MS)
  }

  /** The user pressed the scroll bar, or put a finger or button on the page. */
  holdStart(onScrollBar: boolean) {
    this.holding = true
    if (!onScrollBar) return
    if (this.glide) this.setFollowing(false)
    this.pause(HOLD_MS)
  }

  holdEnd() {
    if (!this.holding) return
    this.holding = false
    this.gestureUntil = Date.now() + GESTURE_MS
  }

  /** The user opened or closed a box. Measured once the box has its new size. */
  userToggle(measure: () => BoxChange) {
    this.toggled = measure
    this.glide = null
    // The key or click was for the box, not for scrolling.
    this.holding = false
    this.gestureUntil = 0
    this.wayDown.until = 0
  }

  handleScroll() {
    const element = this.element
    if (!element) return
    this.finishToggle()
    const distance =
      element.scrollHeight - element.scrollTop - element.clientHeight
    const movedUp = element.scrollTop < this.lastTop - 0.5
    const movedDown = element.scrollTop > this.lastTop + 0.5
    // When the content gets smaller the browser itself moves the page up.
    const sameSize =
      element.scrollHeight === this.lastHeight &&
      element.clientHeight === this.lastClientHeight
    const { until, end } = this.wayDown
    const reachedEnd =
      distance <= END_DISTANCE ||
      (Date.now() < until &&
        end - element.scrollTop - element.clientHeight <= END_DISTANCE)
    const byUser = this.holding || Date.now() < this.gestureUntil

    if (this.following) {
      if (movedUp && distance > 0.5 && (sameSize || byUser)) {
        this.setFollowing(false)
      }
    } else if (distance <= 1 || (movedDown && reachedEnd)) {
      this.setFollowing(true)
    }
    this.remember()
    this.onChange()
  }

  /**
   * The content or the visible area has another size now. The area can also have moved
   * down, because something was put above it: the text then stays where the user reads.
   */
  handleResize(movedDown = 0) {
    this.finishToggle()
    if (!this.following) {
      if (this.element && movedDown) this.element.scrollTop += movedDown
    } else if (!this.glide && Date.now() >= this.pausedUntil) {
      this.moveToEnd()
    }
    this.remember()
    this.onChange()
  }

  /** Goes to the end and stays there, wherever the page is. */
  follow(smooth = false) {
    this.gestureUntil = 0
    this.toggled = null
    this.setFollowing(true)
    if (smooth && this.element) {
      this.glide = { start: Date.now(), from: this.element.scrollTop }
      requestAnimationFrame(this.glideStep)
    } else {
      this.moveToEnd()
    }
    this.remember()
    this.onChange()
  }

  private finishToggle() {
    const { element, toggled } = this
    if (!element || !toggled) return
    this.toggled = null
    const { growth, shift } = toggled()
    if (this.following) {
      if (growth <= END_DISTANCE) return
      this.setFollowing(false)
      this.stoppedByBox = true
    }
    // The browser may have kept the text below the box in place instead.
    element.scrollTop += shift
    this.remember()
    if (this.stoppedByBox && this.distance <= END_DISTANCE) {
      this.setFollowing(true)
    }
  }

  private pause(duration: number) {
    if (!this.following) return
    this.pausedUntil = Date.now() + duration
    clearTimeout(this.timer)
    this.timer = setTimeout(() => this.handleResize(), duration)
  }

  private setFollowing(following: boolean) {
    this.following = following
    this.stoppedByBox = false
    this.pausedUntil = 0
    this.glide = null
    clearTimeout(this.timer)
  }

  private moveToEnd() {
    if (this.element) this.element.scrollTop = this.element.scrollHeight
  }

  // The browser's own smooth movement falls behind a fast answer: it starts
  // again whenever the end moves.
  private readonly glideStep = () => {
    const { element, glide } = this
    if (!element || !glide) return
    const progress = Math.min(1, (Date.now() - glide.start) / GLIDE_MS)
    if (progress < 1) {
      const end = element.scrollHeight - element.clientHeight
      const eased = 1 - (1 - progress) ** 3
      element.scrollTop = glide.from + (end - glide.from) * eased
      requestAnimationFrame(this.glideStep)
    } else {
      this.glide = null
      this.moveToEnd()
    }
    this.remember()
    this.onChange()
  }

  private remember() {
    if (!this.element) return
    this.lastTop = this.element.scrollTop
    this.lastHeight = this.element.scrollHeight
    this.lastClientHeight = this.element.clientHeight
    this.distance = this.lastHeight - this.lastTop - this.lastClientHeight
  }
}
