import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react"

import { ScrollFollower } from "@/features/chat/scroll-follow"

const SCROLL_KEYS: Record<string, "up" | "down" | undefined> = {
  ArrowUp: "up",
  PageUp: "up",
  Home: "up",
  ArrowDown: "down",
  PageDown: "down",
  End: "down",
}

/** Keeps the chat at its end until the user scrolls up. */
export function useChatScroll(sessionId: string) {
  const scrollRef = useRef<HTMLDivElement>(null)
  const contentRef = useRef<HTMLDivElement>(null)
  const followerRef = useRef<ScrollFollower | null>(null)
  const [hasScrolled, setHasScrolled] = useState(false)
  const [isButtonVisible, setIsButtonVisible] = useState(false)

  useLayoutEffect(() => {
    const element = scrollRef.current
    const content = contentRef.current
    if (!element || !content) return

    const follower = new ScrollFollower(() => {
      setHasScrolled(element.scrollTop > 0)
      setIsButtonVisible(follower.isButtonVisible())
    })
    follower.attach(element)
    followerRef.current = follower

    const listeners = new AbortController()
    const { signal } = listeners
    const passive = { signal, passive: true }
    element.addEventListener("scroll", () => follower.handleScroll(), passive)
    element.addEventListener(
      "wheel",
      (event) => {
        if (event.deltaY === 0 || event.ctrlKey) return
        follower.userGesture(event.deltaY < 0 ? "up" : "down")
      },
      passive,
    )
    element.addEventListener(
      "touchmove",
      () => {
        follower.userGesture("up")
        follower.userGesture("down")
      },
      passive,
    )
    window.addEventListener(
      "keydown",
      (event) => {
        const direction =
          event.key === " "
            ? event.shiftKey
              ? "up"
              : "down"
            : SCROLL_KEYS[event.key]
        if (direction) follower.userGesture(direction)
      },
      { signal, capture: true },
    )
    // The scroll bar belongs to the scrolling element itself. The browser may
    // not report its release, so the next movement without a button ends it.
    element.addEventListener(
      "pointerdown",
      (event) => follower.holdStart(event.target === element),
      passive,
    )
    window.addEventListener("pointerup", () => follower.holdEnd(), passive)
    window.addEventListener("pointercancel", () => follower.holdEnd(), passive)
    window.addEventListener(
      "pointermove",
      (event) => {
        if (event.buttons === 0) follower.holdEnd()
      },
      passive,
    )

    // Messages, late images, opened blocks and the message box all change one
    // of these sizes.
    const sizes = new ResizeObserver(() => follower.handleResize())
    sizes.observe(content)
    sizes.observe(element)

    return () => {
      listeners.abort()
      sizes.disconnect()
      follower.detach()
      followerRef.current = null
    }
  }, [])

  const follow = useCallback(() => followerRef.current?.follow(), [])

  const scrollToEnd = useCallback(() => {
    const reduced = window.matchMedia("(prefers-reduced-motion: reduce)")
    followerRef.current?.follow(!reduced.matches)
    // The button goes away; the keyboard can still scroll the chat.
    scrollRef.current?.focus({ preventScroll: true })
  }, [])

  // Another chat starts at its end, wherever the last one was.
  useEffect(() => follow(), [sessionId, follow])

  return {
    scrollRef,
    contentRef,
    hasScrolled,
    isButtonVisible,
    follow,
    scrollToEnd,
  }
}
