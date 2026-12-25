import { getDefaultStore } from "jotai"
import { toast } from "sonner"

import { showAddressProblem } from "@/api/http"
import { getChatRefusal } from "@/api/pico"
import { closeIncognitoChat } from "@/api/sessions"
import {
  loadSessionMessages,
  mergeHistoryMessages,
} from "@/features/chat/history"
import {
  isSessionMemoryEnabled,
  setSessionMemoryPreference,
} from "@/features/chat/memory-preference"
import {
  type ApplyChatSessionPatch,
  type ChatSessionPatch,
  type ChatSessionSnapshot,
  type PicoMessage,
  handlePicoMessage,
} from "@/features/chat/protocol"
import {
  generateSessionId,
  isIncognitoSession,
  markIncognitoSession,
  readStoredSessionId,
  writeStoredSessionId,
} from "@/features/chat/state"
import { invalidateSocket } from "@/features/chat/websocket"
import i18n from "@/i18n"
import {
  type ChatAttachment,
  type ChatMessage,
  getChatState,
  updateChatStore,
} from "@/store/chat"
import { type GatewayState, gatewayAtom } from "@/store/gateway"

const store = getDefaultStore()

interface SessionConnection {
  sessionId: string
  agentId: string
  socket: WebSocket | null
  connecting: boolean
  reconnectTimer: number | null
  reconnectAttempts: number
  lastActivity: number
  closedByUs: boolean
  /** The gateway has not told yet whether a turn is running. */
  awaitsTurnState: boolean
  /** Messages that arrived since the connection was opened. */
  seenMessageIds: Set<string>
}

const NO_ACTIVE_TURN = {
  isTyping: false,
  isTurnActive: false,
  pendingRewind: undefined,
}

const connections = new Map<string, SessionConnection>()
// Chats that may have missed messages while they had no connection.
const missedSessions = new Map<string, { turnActive: boolean }>()
const backgroundSnapshots = new Map<string, ChatSessionSnapshot>()
const MAX_BACKGROUND_CONNECTIONS = 4
const MAX_BACKGROUND_RECONNECTS = 2

let msgIdCounter = 0
let activeSessionIdRef = getChatState().activeSessionId
let chatAgentIdRef = ""
let initialized = false
let unsubscribeGateway: (() => void) | null = null
let hydratePromise: Promise<void> | null = null
let shouldMaintainConnection = false

function needsActiveSessionHydration(): boolean {
  const state = getChatState()
  const storedSessionId = readStoredSessionId()

  return Boolean(
    storedSessionId &&
    storedSessionId === state.activeSessionId &&
    !state.hasHydratedActiveSession,
  )
}

function setActiveSessionId(sessionId: string) {
  activeSessionIdRef = sessionId
  updateChatStore({ activeSessionId: sessionId })
}

function snapshotActiveSession(): ChatSessionSnapshot {
  const state = getChatState()
  return {
    messages: state.messages,
    isTyping: state.isTyping,
    isTurnActive: state.isTurnActive,
    pendingRewind: state.pendingRewind,
    contextUsage: state.contextUsage,
  }
}

let leavingIncognito = false
let closedIncognitoId = ""

function confirmIncognitoLeave(): Promise<boolean> {
  return new Promise((resolve) => {
    updateChatStore({
      incognitoLeave: {
        answer: (leave) => {
          updateChatStore({ incognitoLeave: undefined })
          resolve(leave)
        },
      },
    })
  })
}

/**
 * Ends the open incognito chat before another chat is opened. The user is asked only while
 * it is working. The result is false when the chat stays open.
 */
export async function leaveIncognitoChat(): Promise<boolean> {
  const sessionId = activeSessionIdRef
  if (!isIncognitoSession(sessionId) || sessionId === closedIncognitoId) {
    return true
  }
  if (leavingIncognito) return false

  leavingIncognito = true
  try {
    const { messages, isTyping, isTurnActive } = getChatState()
    if (messages.length > 0) {
      const closed =
        !isTyping &&
        !isTurnActive &&
        (await closeIncognitoChat(sessionId, false))
      if (!closed) {
        if (!(await confirmIncognitoLeave())) return false
        await closeIncognitoChat(sessionId, true)
      }
    }
    closedIncognitoId = sessionId
    clearConnection(sessionId)
    return true
  } catch (error) {
    console.error("Failed to close the incognito chat:", error)
    toast.error(i18n.t("chat.incognitoLeave.failed"))
    return false
  } finally {
    leavingIncognito = false
  }
}

function captureActiveSnapshot() {
  // An incognito chat ends when it is left. A chat that did not load yet has nothing to keep.
  if (
    isIncognitoSession(activeSessionIdRef) ||
    getChatState().historyState !== "ready"
  ) {
    backgroundSnapshots.delete(activeSessionIdRef)
    return
  }
  backgroundSnapshots.set(activeSessionIdRef, snapshotActiveSession())
}

function applyActivePatch(
  patch: ChatSessionPatch | ((prev: ChatSessionSnapshot) => ChatSessionPatch),
) {
  updateChatStore((prev) => (typeof patch === "function" ? patch(prev) : patch))
}

function applySessionPatch(sessionId: string): ApplyChatSessionPatch {
  return (patch) => {
    if (sessionId === activeSessionIdRef) {
      applyActivePatch(patch)
      return
    }

    const prev = backgroundSnapshots.get(sessionId) ?? {
      messages: [],
      isTyping: false,
      isTurnActive: false,
      incomplete: true,
    }
    const next = typeof patch === "function" ? patch(prev) : patch
    backgroundSnapshots.set(sessionId, {
      messages: next.messages ?? prev.messages,
      isTyping: next.isTyping ?? prev.isTyping,
      isTurnActive: next.isTurnActive ?? prev.isTurnActive,
      pendingRewind:
        "pendingRewind" in next ? next.pendingRewind : prev.pendingRewind,
      contextUsage:
        next.contextUsage !== undefined ? next.contextUsage : prev.contextUsage,
      incomplete: prev.incomplete,
    })
  }
}

function sessionSnapshot(sessionId: string): ChatSessionSnapshot | undefined {
  return sessionId === activeSessionIdRef
    ? snapshotActiveSession()
    : backgroundSnapshots.get(sessionId)
}

function markMissed(sessionId: string) {
  // An incognito chat has no stored history to catch up with.
  if (isIncognitoSession(sessionId)) return
  const snapshot = sessionSnapshot(sessionId)
  missedSessions.set(sessionId, {
    turnActive:
      Boolean(snapshot?.isTurnActive || snapshot?.isTyping) ||
      missedSessions.get(sessionId)?.turnActive === true,
  })
}

function closeConnection(connection: SessionConnection) {
  if (connection.socket) markMissed(connection.sessionId)
  connection.closedByUs = true
  if (connection.reconnectTimer !== null) {
    window.clearTimeout(connection.reconnectTimer)
    connection.reconnectTimer = null
  }
  const socket = connection.socket
  connection.socket = null
  connection.connecting = false
  invalidateSocket(socket)
}

function clearConnection(sessionId: string) {
  const connection = connections.get(sessionId)
  if (!connection) return
  closeConnection(connection)
  connections.delete(sessionId)
}

function reconnectActiveSession() {
  clearConnection(activeSessionIdRef)
  if (store.get(gatewayAtom).status === "running") {
    void connectChat()
  }
}

function scheduleConnectionReconnect(
  connection: SessionConnection,
  background: boolean,
) {
  if (
    !shouldMaintainConnection ||
    connection.closedByUs ||
    store.get(gatewayAtom).status !== "running"
  ) {
    return
  }
  if (background && connection.reconnectAttempts >= MAX_BACKGROUND_RECONNECTS) {
    return
  }
  if (connection.reconnectTimer !== null) {
    return
  }

  const delay = Math.min(1000 * 2 ** connection.reconnectAttempts, 5000)
  connection.reconnectAttempts += 1
  connection.reconnectTimer = window.setTimeout(() => {
    connection.reconnectTimer = null
    if (
      connection.closedByUs ||
      connection.socket ||
      !shouldMaintainConnection
    ) {
      return
    }
    void connectSession(connection.sessionId, connection.agentId)
  }, delay)
}

function sessionWebSocketUrl(sessionId: string, agentId: string): string {
  const wsScheme = window.location.protocol === "https:" ? "wss:" : "ws:"
  const incognito = isIncognitoSession(sessionId)
  const memory = incognito || !isSessionMemoryEnabled(sessionId) ? "off" : "on"
  const incognitoParam = incognito ? "&incognito=1" : ""
  const agentParam = agentId ? `&agent=${encodeURIComponent(agentId)}` : ""
  return `${wsScheme}//${window.location.host}/pico/ws?session_id=${encodeURIComponent(sessionId)}&memory=${memory}${incognitoParam}${agentParam}`
}

// Browsers do not say why a chat connection failed, so ask once per page.
let explainedRefusal = false

async function explainRefusal() {
  if (explainedRefusal) return
  explainedRefusal = true
  try {
    const message = await getChatRefusal()
    if (message) showAddressProblem(message)
  } catch {
    explainedRefusal = false // the launcher itself did not answer
  }
}

function connectSession(sessionId: string, agentId: string) {
  if (store.get(gatewayAtom).status !== "running") {
    return
  }
  if (sessionId === activeSessionIdRef && needsActiveSessionHydration()) {
    return
  }

  let connection = connections.get(sessionId)
  if (connection) {
    if (
      connection.socket &&
      (connection.socket.readyState === WebSocket.OPEN ||
        connection.socket.readyState === WebSocket.CONNECTING)
    ) {
      return
    }
    if (connection.reconnectTimer !== null) {
      window.clearTimeout(connection.reconnectTimer)
      connection.reconnectTimer = null
    }
  } else {
    connection = {
      sessionId,
      agentId,
      socket: null,
      connecting: false,
      reconnectTimer: null,
      reconnectAttempts: 0,
      lastActivity: Date.now(),
      closedByUs: false,
      awaitsTurnState: true,
      seenMessageIds: new Set(),
    }
    connections.set(sessionId, connection)
  }

  connection.agentId = agentId
  connection.closedByUs = false
  connection.connecting = true

  const socket = new WebSocket(sessionWebSocketUrl(sessionId, agentId))
  connection.socket = socket

  socket.onopen = () => {
    explainedRefusal = true // this address works
    if (connection.socket !== socket || connection.closedByUs) return
    connection.connecting = false
    connection.reconnectAttempts = 0
    connection.lastActivity = Date.now()
    connection.awaitsTurnState = true
    connection.seenMessageIds.clear()
    if (sessionId === activeSessionIdRef) {
      updateChatStore({ connectionState: "connected" })
    }
  }

  socket.onmessage = (event) => {
    if (connection.socket !== socket || connection.closedByUs) return
    connection.lastActivity = Date.now()
    try {
      const message = JSON.parse(event.data) as PicoMessage
      if (typeof message.payload?.message_id === "string") {
        connection.seenMessageIds.add(message.payload.message_id)
      }
      handlePicoMessage(message, sessionId, applySessionPatch(sessionId))
      if (message.type === "turn.state" && connection.awaitsTurnState) {
        connection.awaitsTurnState = false
        if (sessionId === activeSessionIdRef && mayHaveMissedMessages()) {
          void loadActiveHistory()
        }
      }
    } catch {
      console.warn("Non-JSON message from pico:", event.data)
    }
  }

  socket.onclose = () => {
    if (!connection.closedByUs) void explainRefusal()
    if (connection.socket !== socket) return
    connection.socket = null
    connection.connecting = false
    if (connection.closedByUs) return
    markMissed(sessionId)
    // The turn state is unknown now; the gateway sends it on reconnect.
    applySessionPatch(sessionId)(NO_ACTIVE_TURN)
    if (sessionId === activeSessionIdRef) {
      updateChatStore({ connectionState: "disconnected" })
    }
    scheduleConnectionReconnect(
      connection,
      connection.sessionId !== activeSessionIdRef,
    )
  }

  socket.onerror = () => {
    if (connection.socket !== socket || connection.closedByUs) return
    connection.connecting = false
    if (sessionId === activeSessionIdRef) {
      updateChatStore({ connectionState: "error" })
    }
    scheduleConnectionReconnect(
      connection,
      connection.sessionId !== activeSessionIdRef,
    )
  }
}

export async function connectChat() {
  if (
    store.get(gatewayAtom).status !== "running" ||
    needsActiveSessionHydration()
  ) {
    return
  }

  const existing = connections.get(activeSessionIdRef)
  if (existing?.socket) {
    if (existing.socket.readyState === WebSocket.OPEN) {
      updateChatStore({ connectionState: "connected" })
      return
    }
    if (existing.socket.readyState === WebSocket.CONNECTING) {
      updateChatStore({ connectionState: "connecting" })
      return
    }
  }

  updateChatStore({ connectionState: "connecting" })
  connectSession(activeSessionIdRef, chatAgentIdRef)
}

export function disconnectChat() {
  shouldMaintainConnection = false
  for (const connection of [...connections.values()]) {
    closeConnection(connection)
  }
  connections.clear()
  backgroundSnapshots.clear()
  updateChatStore({
    connectionState: "disconnected",
    ...NO_ACTIVE_TURN,
  })
}

// A browser can keep a page that was left in memory, together with its connections. The
// server would then take the chat for open and send a reminder of an incognito chat to
// a page that nobody sees.
function closeConnectionsOfHiddenPage() {
  shouldMaintainConnection = false
  for (const connection of [...connections.values()]) {
    closeConnection(connection)
  }
  connections.clear()
}

// setChatAgent targets the next Pico WebSocket connections at a specific agent.
export function setChatAgent(agentId: string) {
  const next = agentId.trim()
  if (next === chatAgentIdRef) return
  chatAgentIdRef = next
  if (shouldMaintainConnection) {
    reconnectActiveSession()
  }
}

function enforceBackgroundLimit() {
  const background = [...connections.values()]
    .filter((connection) => connection.sessionId !== activeSessionIdRef)
    .sort((a, b) => a.lastActivity - b.lastActivity)
  const excess = background.length - MAX_BACKGROUND_CONNECTIONS
  if (excess <= 0) return
  for (const connection of background.slice(0, excess)) {
    clearConnection(connection.sessionId)
  }
}

// Reports whether the gateway may have sent something between the last look into the
// history and this connection.
function mayHaveMissedMessages(): boolean {
  if (isIncognitoSession(activeSessionIdRef)) return false
  const { messages, isTurnActive } = getChatState()
  const last = messages.at(-1)
  const unanswered =
    last !== undefined &&
    (last.role === "user" || (last.kind ?? "normal") !== "normal")
  return missedSessions.has(activeSessionIdRef) || isTurnActive || unanswered
}

// Reports which messages of the page are left over from a turn that went on without it.
// What the gateway still sends or has stored is newer.
function lostMessages(
  sessionId: string,
  messages: ChatMessage[],
): (message: ChatMessage) => boolean {
  if (!missedSessions.get(sessionId)?.turnActive) return () => false
  const seen = connections.get(sessionId)?.seenMessageIds
  const lastUser = messages.map((message) => message.role).lastIndexOf("user")
  const lost = new Set(
    messages
      .slice(lastUser + 1)
      .map((message) => message.id)
      .filter((id) => !seen?.has(id)),
  )
  return (message) => lost.has(message.id)
}

let historyRequest = 0

// Loads the stored messages of the open chat. The result of an older request, or of a chat
// that is not open any more, is dropped.
async function loadActiveHistory() {
  const sessionId = activeSessionIdRef
  const request = ++historyRequest
  const isCurrent = () =>
    request === historyRequest && activeSessionIdRef === sessionId

  if (getChatState().historyState !== "ready") {
    updateChatStore({ historyState: "loading" })
  }
  const missed = missedSessions.get(sessionId)
  try {
    const history = await loadSessionMessages(sessionId)
    if (!isCurrent()) return
    updateChatStore((prev) => ({
      messages: mergeHistoryMessages(
        history,
        prev.messages,
        lostMessages(sessionId, prev.messages),
      ),
      historyState: "ready",
      hasHydratedActiveSession: true,
    }))
    // The connection can have been lost again in the meantime.
    if (missedSessions.get(sessionId) === missed) {
      missedSessions.delete(sessionId)
    }
  } catch (error) {
    console.error("Failed to load the chat history:", error)
    if (!isCurrent()) return
    updateChatStore({ historyState: "failed", hasHydratedActiveSession: true })
  }
}

/** Loads the history again after it failed. */
export async function retryChatHistory() {
  await loadActiveHistory()
}

export async function hydrateActiveSession() {
  if (hydratePromise) {
    return hydratePromise
  }

  const state = getChatState()
  const storedSessionId = readStoredSessionId()

  if (
    !storedSessionId ||
    state.hasHydratedActiveSession ||
    storedSessionId !== state.activeSessionId
  ) {
    if (!state.hasHydratedActiveSession) {
      updateChatStore({ hasHydratedActiveSession: true })
    }
    return
  }

  updateChatStore({ historyState: "loading" })
  hydratePromise = loadActiveHistory().finally(() => {
    hydratePromise = null
  })
  return hydratePromise
}

interface SendChatMessageInput {
  content: string
  attachments?: ChatAttachment[]
}

export function sendChatMessage({
  content,
  attachments = [],
}: SendChatMessageInput) {
  const connection = connections.get(activeSessionIdRef)
  const socket = connection?.socket
  if (!socket || socket.readyState !== WebSocket.OPEN) {
    console.warn("WebSocket not connected")
    return false
  }

  const normalizedContent = content.trim()
  const imageAttachments = attachments
    .filter((attachment) => attachment.type === "image" && attachment.url)
    .map((attachment) => ({ ...attachment }))
  const fileAttachments = attachments
    .filter(
      (attachment) =>
        attachment.type !== "image" &&
        Boolean(attachment.text?.trim()) &&
        Boolean(attachment.filename?.trim()),
    )
    .map((attachment) => ({ ...attachment }))
  const normalizedAttachments = [...imageAttachments, ...fileAttachments]

  if (!normalizedContent && normalizedAttachments.length === 0) {
    return false
  }

  const id = `msg-${++msgIdCounter}-${Date.now()}`

  updateChatStore((prev) => ({
    messages: [
      ...prev.messages,
      {
        id,
        role: "user",
        content: normalizedContent,
        attachments:
          normalizedAttachments.length > 0 ? normalizedAttachments : undefined,
        timestamp: Date.now(),
      },
    ],
    isTyping: true,
  }))

  try {
    const payload: Record<string, unknown> = {
      content: normalizedContent,
      media: imageAttachments.map((attachment) => attachment.url),
    }
    // The chat that a page starts with is not stored until it is used.
    if (!isIncognitoSession(activeSessionIdRef)) {
      writeStoredSessionId(activeSessionIdRef)
    }
    if (fileAttachments.length > 0) {
      payload.attachments = fileAttachments.map((attachment) => ({
        type: "file",
        filename: attachment.filename,
        content_type: attachment.contentType,
        text: attachment.text,
      }))
    }

    socket.send(
      JSON.stringify({
        type: "message.send",
        id,
        session_id: activeSessionIdRef,
        payload,
      }),
    )
    return true
  } catch (error) {
    console.error("Failed to send pico message:", error)
    updateChatStore((prev) => ({
      messages: prev.messages.filter((message) => message.id !== id),
      isTyping: false,
    }))
    return false
  }
}

export function stopActiveTurn() {
  const connection = connections.get(activeSessionIdRef)
  const socket = connection?.socket
  if (!socket || socket.readyState !== WebSocket.OPEN) {
    return false
  }
  const id = `msg-${++msgIdCounter}-${Date.now()}`
  try {
    socket.send(
      JSON.stringify({
        type: "message.send",
        id,
        session_id: activeSessionIdRef,
        payload: { content: "/stop", media: [] },
      }),
    )
    return true
  } catch (error) {
    console.error("Failed to send stop command:", error)
    return false
  }
}

/**
 * Re-runs the last user turn. The gateway truncates everything after that user
 * message before generating a new answer, so a bad or leaked tool reply does
 * not stay in context.
 */
export function regenerateLastAnswer() {
  const connection = connections.get(activeSessionIdRef)
  const socket = connection?.socket
  if (!socket || socket.readyState !== WebSocket.OPEN) {
    return false
  }

  const current = getChatState()
  let lastUserIndex = -1
  for (let index = current.messages.length - 1; index >= 0; index -= 1) {
    if (current.messages[index].role === "user") {
      lastUserIndex = index
      break
    }
  }
  if (lastUserIndex < 0) return false
  const lastUser = current.messages[lastUserIndex]
  const previousMessages = current.messages

  const imageAttachments = (lastUser.attachments ?? [])
    .filter((attachment) => attachment.type === "image" && attachment.url)
    .map((attachment) => attachment.url)
  const fileAttachments = (lastUser.attachments ?? [])
    .filter(
      (attachment) =>
        attachment.type !== "image" &&
        Boolean(attachment.text?.trim()) &&
        Boolean(attachment.filename?.trim()),
    )
    .map((attachment) => ({
      type: "file",
      filename: attachment.filename,
      content_type: attachment.contentType,
      text: attachment.text,
    }))

  const payload: Record<string, unknown> = {
    content: lastUser.content.trim() || "(regenerate)",
    media: imageAttachments,
    regenerate: true,
  }
  if (fileAttachments.length > 0) {
    payload.attachments = fileAttachments
  }

  const id = `msg-${++msgIdCounter}-${Date.now()}`
  updateChatStore((prev) => ({
    messages: prev.messages.slice(0, lastUserIndex + 1),
    isTyping: true,
    pendingRewind: { requestId: id, messages: previousMessages },
  }))
  try {
    socket.send(
      JSON.stringify({
        type: "message.send",
        id,
        session_id: activeSessionIdRef,
        payload,
      }),
    )
    return true
  } catch (error) {
    console.error("Failed to regenerate the last answer:", error)
    updateChatStore(() => ({
      messages: previousMessages,
      isTyping: false,
      pendingRewind: undefined,
    }))
    return false
  }
}

export function editLastUserMessage(
  content: string,
  attachments: ChatAttachment[] = [],
) {
  const connection = connections.get(activeSessionIdRef)
  const socket = connection?.socket
  if (!socket || socket.readyState !== WebSocket.OPEN) {
    return false
  }

  const current = getChatState()
  let lastUserIndex = -1
  for (let index = current.messages.length - 1; index >= 0; index -= 1) {
    if (current.messages[index].role === "user") {
      lastUserIndex = index
      break
    }
  }
  if (lastUserIndex < 0) return false

  const trimmed = content.trim()
  if (trimmed === "" && attachments.length === 0) return false

  const imageAttachments = attachments
    .filter((attachment) => attachment.type === "image" && attachment.url)
    .map((attachment) => attachment.url)
  const fileAttachments = attachments
    .filter(
      (attachment) =>
        attachment.type !== "image" &&
        Boolean(attachment.text?.trim()) &&
        Boolean(attachment.filename?.trim()),
    )
    .map((attachment) => ({
      type: "file",
      filename: attachment.filename,
      content_type: attachment.contentType,
      text: attachment.text,
    }))

  const payload: Record<string, unknown> = {
    content: trimmed,
    media: imageAttachments,
    edit_last: true,
  }
  if (fileAttachments.length > 0) {
    payload.attachments = fileAttachments
  }

  const previousMessages = current.messages
  const editedMessage = {
    ...current.messages[lastUserIndex],
    content: trimmed,
    attachments: attachments.length > 0 ? attachments : undefined,
  }
  const id = `msg-${++msgIdCounter}-${Date.now()}`
  updateChatStore((prev) => ({
    messages: [...prev.messages.slice(0, lastUserIndex), editedMessage],
    isTyping: true,
    pendingRewind: { requestId: id, messages: previousMessages },
  }))
  try {
    socket.send(
      JSON.stringify({
        type: "message.send",
        id,
        session_id: activeSessionIdRef,
        payload,
      }),
    )
    return true
  } catch (error) {
    console.error("Failed to edit the last message:", error)
    updateChatStore(() => ({
      messages: previousMessages,
      isTyping: false,
      pendingRewind: undefined,
    }))
    return false
  }
}

/** The result is false when the user stayed in an incognito chat. */
export async function switchChatSession(
  sessionId: string,
  agentId?: string,
): Promise<boolean> {
  if (sessionId === activeSessionIdRef) {
    if (agentId !== undefined && agentId.trim() !== chatAgentIdRef) {
      chatAgentIdRef = agentId.trim()
      reconnectActiveSession()
    }
    return true
  }
  if (!(await leaveIncognitoChat())) return false

  captureActiveSnapshot()
  if (agentId !== undefined) {
    chatAgentIdRef = agentId.trim()
  }
  setActiveSessionId(sessionId)

  const cached = backgroundSnapshots.get(sessionId)
  const live = connections.get(sessionId)?.socket?.readyState === WebSocket.OPEN
  backgroundSnapshots.delete(sessionId)
  updateChatStore({
    messages: cached?.messages ?? [],
    isTyping: cached?.isTyping ?? false,
    isTurnActive: cached?.isTurnActive ?? false,
    pendingRewind: cached?.pendingRewind,
    contextUsage: cached?.contextUsage,
    historyState: cached && !cached.incomplete ? "ready" : "loading",
    hasHydratedActiveSession: true,
  })

  // With a connection that was never lost, the cached messages are complete.
  if (!cached || cached.incomplete || !live || missedSessions.has(sessionId)) {
    await loadActiveHistory()
    if (activeSessionIdRef !== sessionId) return true
  }

  if (store.get(gatewayAtom).status === "running") {
    shouldMaintainConnection = true
    await connectChat()
  }
  enforceBackgroundLimit()
  return true
}

export async function newChatSession(agentId?: string) {
  const targetAgent = agentId?.trim()
  const agentChanged = Boolean(targetAgent && targetAgent !== chatAgentIdRef)
  if (
    !agentChanged &&
    getChatState().messages.length === 0 &&
    !isIncognitoSession(activeSessionIdRef)
  ) {
    return
  }
  if (!(await leaveIncognitoChat())) return

  captureActiveSnapshot()
  if (targetAgent) {
    chatAgentIdRef = targetAgent
  }

  setActiveSessionId(generateSessionId())
  updateChatStore({
    messages: [],
    ...NO_ACTIVE_TURN,
    historyState: "ready",
    hasHydratedActiveSession: true,
    contextUsage: undefined,
  })

  if (store.get(gatewayAtom).status === "running") {
    shouldMaintainConnection = true
    await connectChat()
  }
  enforceBackgroundLimit()
}

export async function newIncognitoChatSession(agentId?: string) {
  if (!(await leaveIncognitoChat())) return
  captureActiveSnapshot()
  if (agentId !== undefined) {
    chatAgentIdRef = agentId.trim()
  }
  const sessionId = generateSessionId()
  markIncognitoSession(sessionId)
  setActiveSessionId(sessionId)
  updateChatStore({
    messages: [],
    ...NO_ACTIVE_TURN,
    historyState: "ready",
    hasHydratedActiveSession: true,
    contextUsage: undefined,
  })

  if (store.get(gatewayAtom).status === "running") {
    shouldMaintainConnection = true
    await connectChat()
  }
  enforceBackgroundLimit()
}

export function isActiveSessionMemoryEnabled(): boolean {
  if (isIncognitoSession(activeSessionIdRef)) {
    return false
  }
  return isSessionMemoryEnabled(activeSessionIdRef)
}

export function setActiveSessionMemoryEnabled(enabled: boolean) {
  if (isIncognitoSession(activeSessionIdRef)) {
    return
  }
  setSessionMemoryPreference(activeSessionIdRef, enabled)
  if (store.get(gatewayAtom).status === "running") {
    reconnectActiveSession()
  }
}

export function initializeChatStore() {
  if (initialized) {
    return
  }

  initialized = true
  activeSessionIdRef = getChatState().activeSessionId
  let lastGatewayStatus: GatewayState | null = null

  const syncConnectionWithGateway = (force: boolean = false) => {
    const gatewayStatus = store.get(gatewayAtom).status
    if (!force && gatewayStatus === lastGatewayStatus) {
      return
    }
    lastGatewayStatus = gatewayStatus

    if (gatewayStatus === "running") {
      shouldMaintainConnection = true
      if (needsActiveSessionHydration()) {
        return
      }
      void connectChat()
      return
    }

    if (gatewayStatus === "stopped" || gatewayStatus === "error") {
      disconnectChat()
    }
  }

  const unsubscribe = store.sub(gatewayAtom, syncConnectionWithGateway)
  const onPageShow = (event: PageTransitionEvent) => {
    if (event.persisted) {
      syncConnectionWithGateway(true)
    }
  }
  globalThis.addEventListener?.("pagehide", closeConnectionsOfHiddenPage)
  globalThis.addEventListener?.("pageshow", onPageShow)
  unsubscribeGateway = () => {
    unsubscribe()
    globalThis.removeEventListener?.("pagehide", closeConnectionsOfHiddenPage)
    globalThis.removeEventListener?.("pageshow", onPageShow)
  }

  if (!readStoredSessionId()) {
    updateChatStore({ hasHydratedActiveSession: true })
    syncConnectionWithGateway(true)
    return
  }

  void hydrateActiveSession().finally(() => {
    if (!initialized) {
      return
    }
    syncConnectionWithGateway(true)
  })
}

export function teardownChatStore() {
  unsubscribeGateway?.()
  unsubscribeGateway = null
  initialized = false
  disconnectChat()
}
