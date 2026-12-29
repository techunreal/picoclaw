import {
  IconCheck,
  IconChevronDown,
  IconGhost,
  IconPlus,
} from "@tabler/icons-react"
import { useQuery, useQueryClient } from "@tanstack/react-query"
import { useAtomValue, useSetAtom } from "jotai"
import {
  type ChangeEvent,
  type ClipboardEvent,
  type DragEvent,
  Fragment,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react"
import { useTranslation } from "react-i18next"
import { toast } from "sonner"

import { agentModelPrimary, getAgents } from "@/api/agents"
import { getSessions } from "@/api/sessions"
import { AgentAvatar } from "@/components/agent-avatar"
import { AssistantMessage } from "@/components/chat/assistant-message"
import {
  ChatComposer,
  type ChatInputDisabledReason,
} from "@/components/chat/chat-composer"
import { ChatEmptyState } from "@/components/chat/chat-empty-state"
import { ChatHistoryState } from "@/components/chat/chat-history-state"
import { ChatMemoryToggle } from "@/components/chat/chat-memory-toggle"
import {
  CompactionNote,
  CompactionNotice,
} from "@/components/chat/compaction-note"
import { EditUserMessageDialog } from "@/components/chat/edit-user-message-dialog"
import { FileChangeNotes } from "@/components/chat/file-change-notes"
import { IncognitoLeaveDialog } from "@/components/chat/incognito-leave-dialog"
import { ModelSelector } from "@/components/chat/model-selector"
import { ScrollToEndButton } from "@/components/chat/scroll-to-end-button"
import { TypingIndicator } from "@/components/chat/typing-indicator"
import { UserMessage } from "@/components/chat/user-message"
import { PageHeader } from "@/components/page-header"
import { PermissionMenu } from "@/components/permissions/permission-menu"
import { WaitingNote } from "@/components/permissions/waiting-note"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { stripAttachmentBlocks } from "@/features/chat/attachment-blocks"
import {
  CHAT_ATTACHMENT_ACCEPT,
  getTransferredFiles,
  hasFileTransfer,
} from "@/features/chat/attachment-input"
import { detailBlockKeys, displayModeFor } from "@/features/chat/chat-display"
import { isCompactCommand } from "@/features/chat/compaction"
import { leaveIncognitoChat } from "@/features/chat/controller"
import {
  addFilesToDraft,
  chatDraftAtom,
  clearDraft,
  isDraftReady,
  readyAttachments,
  removeDraftItem,
  restoreDraft,
  setChoosingFile,
  setDraftInput,
} from "@/features/chat/draft"
import { fileChangesByMessage } from "@/features/chat/file-changes"
import { stripLeakedText } from "@/features/chat/leaked-text"
import { isIncognitoSession } from "@/features/chat/state"
import { holdsUpChat } from "@/features/permissions/questions"
import { usePermissions } from "@/features/permissions/use-permissions"
import { useChatModels } from "@/hooks/use-chat-models"
import { useChatScroll } from "@/hooks/use-chat-scroll"
import { useGateway } from "@/hooks/use-gateway"
import { usePicoChat } from "@/hooks/use-pico-chat"
import type { ConnectionState } from "@/store/chat"
import type { ChatAttachment } from "@/store/chat"
import {
  chatAtom,
  chatDisplayAtom,
  pendingAgentChatAtom,
  pendingSessionAtom,
} from "@/store/chat"
import type { GatewayState } from "@/store/gateway"

const EMPTY_ATTACHMENTS: ChatAttachment[] = []

function resolveChatInputDisabledReason({
  hasDefaultModel,
  connectionState,
  gatewayState,
}: {
  hasDefaultModel: boolean
  connectionState: ConnectionState
  gatewayState: GatewayState
}): ChatInputDisabledReason | null {
  if (gatewayState === "unknown") {
    return "gatewayUnknown"
  }

  if (gatewayState === "starting") {
    return "gatewayStarting"
  }

  if (gatewayState === "restarting") {
    return "gatewayRestarting"
  }

  if (gatewayState === "stopping") {
    return "gatewayStopping"
  }

  if (gatewayState === "stopped") {
    return "gatewayStopped"
  }

  if (gatewayState === "error") {
    return "gatewayError"
  }

  if (connectionState === "connecting") {
    return "websocketConnecting"
  }

  if (connectionState === "error") {
    return "websocketError"
  }

  if (connectionState === "disconnected") {
    return "websocketDisconnected"
  }

  if (!hasDefaultModel) {
    return "noDefaultModel"
  }

  return null
}

export function ChatPage() {
  const { t } = useTranslation()
  const fileInputRef = useRef<HTMLInputElement>(null)
  const dragDepthRef = useRef(0)
  const draft = useAtomValue(chatDraftAtom)
  useEffect(() => {
    const lost = restoreDraft()
    const notes: string[] = []
    if (lost.files.length > 0) {
      const name = lost.files.join(", ")
      notes.push(t("chat.filesLostOnReload", { name }))
    }
    if (lost.wasChoosing) notes.push(t("chat.photoLostOnReload"))
    // The place where notes appear is ready only after this page.
    window.setTimeout(() => {
      for (const note of notes) {
        toast.warning(note, { duration: Infinity, closeButton: true })
      }
    })
  }, [t])
  // The page is still there after the camera or the file window was closed.
  useEffect(() => {
    const listeners = new AbortController()
    const onReturn = () => {
      if (document.visibilityState === "visible") setChoosingFile(false)
    }
    const options = { signal: listeners.signal }
    document.addEventListener("visibilitychange", onReturn, options)
    window.addEventListener("focus", onReturn, options)
    return () => listeners.abort()
  }, [])
  const [editMessageId, setEditMessageId] = useState<string | null>(null)
  const [isDragActive, setIsDragActive] = useState(false)
  const chatDisplay = useAtomValue(chatDisplayAtom)
  // Blocks that the user opened or closed by hand, by session and place.
  const [toggledBlocks, setToggledBlocks] = useState<Record<string, boolean>>(
    {},
  )

  const { activeSessionId: activeSessionIdForAgent, historyState } =
    useAtomValue(chatAtom)
  const sessionsQuery = useQuery({
    queryKey: ["sidebar-sessions"],
    queryFn: () => getSessions(0, 50),
    refetchInterval: 3000,
  })
  const activeSessionAgent = sessionsQuery.data?.find(
    (session) => session.id === activeSessionIdForAgent,
  )?.agent_id
  const activeSessionRunning =
    sessionsQuery.data?.find(
      (session) => session.id === activeSessionIdForAgent,
    )?.running === true
  const [selectedAgentId, setSelectedAgentId] = useState("main")
  useEffect(() => {
    if (activeSessionAgent) setSelectedAgentId(activeSessionAgent)
  }, [activeSessionAgent])
  const chatAgentId = activeSessionAgent || selectedAgentId

  const {
    messages,
    connectionState,
    isTyping,
    isTurnActive,
    canRewind,
    activeSessionId,
    contextUsage,
    compaction,
    serverWait,
    sendMessage,
    sendAgain,
    stopActiveTurn,
    regenerateLast,
    editLast,
    switchSession,
    newChat,
    newIncognitoChat,
  } = usePicoChat(chatAgentId)
  const changesByMessage = useMemo(
    () => fileChangesByMessage(messages),
    [messages],
  )
  const {
    scrollRef,
    contentRef,
    hasScrolled,
    isButtonVisible,
    follow,
    scrollToEnd,
  } = useChatScroll(activeSessionId)
  const isIncognito = isIncognitoSession(activeSessionId)
  const { state: permissions } = usePermissions()
  const isWaiting =
    permissions.questions?.some((question) =>
      holdsUpChat(question, activeSessionId),
    ) ?? false
  let lastUserIndex = -1
  for (let index = messages.length - 1; index >= 0; index -= 1) {
    if (messages[index].role === "user") {
      lastUserIndex = index
      break
    }
  }
  const lastAssistantId =
    lastUserIndex < 0
      ? ""
      : ([...messages.slice(lastUserIndex + 1)]
          .reverse()
          .find(
            (message) =>
              message.role === "assistant" &&
              displayModeFor(chatDisplay, message.kind) !== "hidden",
          )?.id ?? "")
  const canRewindMessage =
    canRewind && !isCompactCommand(messages[lastUserIndex])
  const blockKeys = detailBlockKeys(messages)
  const editMessage =
    editMessageId === null
      ? null
      : (messages.find((message) => message.id === editMessageId) ?? null)

  const queryClient = useQueryClient()
  // The session list is polled; refresh it with the turn so that its running
  // state does not keep the stop button after the turn has ended.
  useEffect(() => {
    void queryClient.invalidateQueries({ queryKey: ["sidebar-sessions"] })
  }, [isTurnActive, queryClient])
  const agentsQuery = useQuery({
    queryKey: ["sidebar-agents"],
    queryFn: getAgents,
  })
  const chatAgent = agentsQuery.data?.agents.find(
    (agent) => agent.id === chatAgentId,
  )
  const chatAgentName =
    chatAgent?.name?.trim() || (chatAgentId === "main" ? "Pico" : chatAgentId)

  const agentOptions = (() => {
    const list = agentsQuery.data?.agents ?? []
    const options = list.map((agent) => ({
      id: agent.id,
      name: agent.name?.trim() || (agent.id === "main" ? "Pico" : agent.id),
      avatar: agent.avatar,
    }))
    if (!options.some((agent) => agent.id === "main")) {
      options.unshift({ id: "main", name: "Pico", avatar: undefined })
    }
    return options
  })()

  const handleAgentChange = async (nextAgentId: string) => {
    // First, because the chat would otherwise move to the other agent.
    if (!(await leaveIncognitoChat())) return
    setSelectedAgentId(nextAgentId)
    const latest = sessionsQuery.data?.find(
      (session) => (session.agent_id || "main") === nextAgentId,
    )
    if (latest) {
      void switchSession(latest.id, nextAgentId)
      return
    }
    void newChat(nextAgentId)
  }

  const pendingSessionId = useAtomValue(pendingSessionAtom)
  const setPendingSessionId = useSetAtom(pendingSessionAtom)
  useEffect(() => {
    if (!pendingSessionId) return
    const agent = sessionsQuery.data?.find(
      (session) => session.id === pendingSessionId,
    )?.agent_id
    void switchSession(pendingSessionId, agent)
    setPendingSessionId(null)
  }, [pendingSessionId, switchSession, setPendingSessionId, sessionsQuery.data])

  const pendingAgentChat = useAtomValue(pendingAgentChatAtom)
  const setPendingAgentChat = useSetAtom(pendingAgentChatAtom)
  useEffect(() => {
    if (!pendingAgentChat) return
    setPendingAgentChat(null)
    void leaveIncognitoChat().then((left) => {
      if (!left) return
      setSelectedAgentId(pendingAgentChat)
      void newChat(pendingAgentChat)
    })
  }, [pendingAgentChat, newChat, setPendingAgentChat])

  const { state: gwState } = useGateway()
  const isGatewayRunning = gwState === "running"

  const {
    defaultModelName,
    hasAvailableModels,
    apiKeyModels,
    oauthModels,
    localModels,
    settingDefault,
    settingAgentModel,
    handleSetDefault,
    handleSetAgentModel,
  } = useChatModels({ isConnected: isGatewayRunning })

  const isMainAgent = chatAgentId === "main" || !chatAgent
  const globalDefaultModel = defaultModelName
  const chatModelName = isMainAgent
    ? globalDefaultModel
    : chatAgent?.effective_model ||
      agentModelPrimary(chatAgent?.model) ||
      globalDefaultModel
  const chatModelSource = isMainAgent
    ? "global"
    : chatAgent?.model_source ||
      (agentModelPrimary(chatAgent?.model) ? "override" : "global")
  const chatModelInherited = chatModelSource === "global"
  const chatModelFromFrontmatter = chatModelSource === "frontmatter"

  const handleSetChatModel = async (modelName: string) => {
    if (modelName === "__pin__") {
      if (!chatModelName) return
      const result = await handleSetAgentModel(chatAgentId, chatModelName)
      if (result) {
        await queryClient.invalidateQueries({ queryKey: ["sidebar-agents"] })
      }
      return
    }
    if (modelName === "__global__") {
      const result = await handleSetAgentModel(chatAgentId, null)
      if (result) {
        await queryClient.invalidateQueries({ queryKey: ["sidebar-agents"] })
      }
      return
    }
    if (modelName === chatModelName) {
      // An inheriting agent can pin the current global model as its own
      // override. Pico itself is always global, so selecting the same model is
      // a no-op there.
      if (!(chatModelInherited && !isMainAgent)) return
    }
    if (isMainAgent) {
      await handleSetDefault(modelName)
      await queryClient.invalidateQueries({ queryKey: ["sidebar-agents"] })
      return
    }
    const result = await handleSetAgentModel(chatAgentId, modelName)
    if (result) {
      await queryClient.invalidateQueries({ queryKey: ["sidebar-agents"] })
    }
  }

  const hasDefaultModel = Boolean(defaultModelName)
  const inputDisabledReason = resolveChatInputDisabledReason({
    hasDefaultModel,
    connectionState,
    gatewayState: gwState,
  })
  const canInput = inputDisabledReason === null

  // After the page was in the background the connection is checked first. The message
  // stays in the box until it is really sent.
  const [isSending, setIsSending] = useState(false)
  const canSubmit = canInput && isDraftReady(draft) && !isSending

  const handleSend = async () => {
    if (!canSubmit) return
    const result = sendMessage({
      content: draft.input,
      attachments: readyAttachments(draft.items),
    })
    if (typeof result !== "boolean") setIsSending(true)
    const sent = await result
    setIsSending(false)
    if (sent) {
      clearDraft()
      follow()
    }
  }

  // Files are added whatever the connection does; only sending waits for it. A phone
  // is still reconnecting when it comes back from its camera.
  const handleFileSelection = (event: ChangeEvent<HTMLInputElement>) => {
    const files = Array.from(event.target.files ?? [])
    event.target.value = ""
    void addFilesToDraft(files, t)
  }

  const resetDragState = () => {
    dragDepthRef.current = 0
    setIsDragActive(false)
  }

  const handleComposerPaste = (event: ClipboardEvent<HTMLTextAreaElement>) => {
    void addFilesToDraft(getTransferredFiles(event.clipboardData), t)
  }

  const handleComposerDragEnter = (event: DragEvent<HTMLDivElement>) => {
    if (!hasFileTransfer(event.dataTransfer)) {
      return
    }

    event.preventDefault()
    dragDepthRef.current += 1
    setIsDragActive(true)
  }

  const handleComposerDragLeave = (event: DragEvent<HTMLDivElement>) => {
    if (!hasFileTransfer(event.dataTransfer)) {
      return
    }

    event.preventDefault()
    dragDepthRef.current = Math.max(0, dragDepthRef.current - 1)
    if (dragDepthRef.current === 0) {
      setIsDragActive(false)
    }
  }

  const handleComposerDragOver = (event: DragEvent<HTMLDivElement>) => {
    if (!hasFileTransfer(event.dataTransfer)) {
      return
    }

    event.preventDefault()
    event.dataTransfer.dropEffect = "copy"
  }

  const handleComposerDrop = (event: DragEvent<HTMLDivElement>) => {
    if (!hasFileTransfer(event.dataTransfer)) {
      return
    }

    event.preventDefault()
    const files = getTransferredFiles(event.dataTransfer)
    resetDragState()
    if (files.length === 0) {
      toast.error(t("chat.noFileReceived"))
      return
    }
    void addFilesToDraft(files, t)
  }

  return (
    <div className="bg-background/95 flex h-full flex-col">
      <PageHeader
        title={
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <button
                type="button"
                className="hover:bg-accent flex w-full items-center gap-2 rounded-lg px-1.5 py-1"
                title={chatAgentName}
              >
                <AgentAvatar
                  agentId={chatAgentId}
                  avatar={chatAgent?.avatar}
                  name={chatAgentName}
                  fallback={chatAgent ? undefined : "🦞"}
                  size="md"
                  className="border-border/50 border"
                />
                <span className="truncate">{chatAgentName}</span>
                <IconChevronDown className="size-4 shrink-0 opacity-60" />
              </button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="start" className="min-w-56">
              {agentOptions.map((option) => (
                <DropdownMenuItem
                  key={option.id}
                  onSelect={() => void handleAgentChange(option.id)}
                  className="gap-2"
                >
                  <AgentAvatar
                    agentId={option.id}
                    avatar={option.avatar}
                    name={option.name}
                    fallback={option.id === "main" ? "🦞" : undefined}
                    size="sm"
                  />
                  <span>{option.name}</span>
                  {option.id === chatAgentId && (
                    <IconCheck className="ml-auto size-4" />
                  )}
                </DropdownMenuItem>
              ))}
            </DropdownMenuContent>
          </DropdownMenu>
        }
        className={`@container transition-shadow ${
          hasScrolled ? "shadow-xs" : "shadow-none"
        }`}
        titleExtra={
          hasAvailableModels && (
            <ModelSelector
              defaultModelName={chatModelName || defaultModelName}
              apiKeyModels={apiKeyModels}
              oauthModels={oauthModels}
              localModels={localModels}
              badgeLabel={
                chatModelInherited
                  ? t("models.globalBadge")
                  : chatModelFromFrontmatter
                    ? t("models.frontmatterBadge")
                    : undefined
              }
              badgeTitle={
                chatModelInherited
                  ? t("models.globalDefaultHint", {
                      model: globalDefaultModel,
                    })
                  : chatModelFromFrontmatter
                    ? t("models.frontmatterHint")
                    : undefined
              }
              globalDefaultModelName={globalDefaultModel}
              canUseGlobalDefault={
                !isMainAgent && chatModelSource === "override"
              }
              canPinCurrentModel={!isMainAgent && chatModelInherited}
              disabled={
                settingDefault || settingAgentModel || chatModelFromFrontmatter
              }
              onValueChange={handleSetChatModel}
            />
          )
        }
      >
        <PermissionMenu />

        <ChatMemoryToggle sessionId={activeSessionId} />

        {isIncognito && (
          <span
            className="border-border/60 text-muted-foreground inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-xs"
            title={t("chat.incognitoHint")}
          >
            <IconGhost className="size-3.5" />
            <span className="sr-only @4xl:not-sr-only">
              {t("chat.incognitoBadge")}
            </span>
          </span>
        )}

        <div className="hidden items-center gap-2 @lg:flex">
          <Button
            variant="secondary"
            size="sm"
            onClick={() => void newChat(selectedAgentId)}
            title={t("chat.newChat")}
            aria-label={t("chat.newChat")}
            className="h-9 gap-2"
          >
            <IconPlus className="size-4" />
            <span className="hidden @4xl:inline">{t("chat.newChat")}</span>
          </Button>

          <Button
            variant="outline"
            size="sm"
            onClick={() => void newIncognitoChat(selectedAgentId)}
            title={t("chat.newIncognitoChat")}
            aria-label={t("chat.newIncognitoChat")}
            className="h-9 gap-2"
          >
            <IconGhost className="size-4" />
            <span className="hidden @4xl:inline">
              {t("chat.incognitoBadge")}
            </span>
          </Button>
        </div>

        <div className="@lg:hidden">
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button
                variant="secondary"
                size="sm"
                className="h-9 w-9 p-0"
                aria-label={t("chat.newChat")}
              >
                <IconPlus className="size-4" />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="min-w-48">
              <DropdownMenuItem
                onSelect={() => void newChat(selectedAgentId)}
                className="gap-2"
              >
                <IconPlus className="size-4" />
                {t("chat.newChat")}
              </DropdownMenuItem>
              <DropdownMenuItem
                onSelect={() => void newIncognitoChat(selectedAgentId)}
                className="gap-2"
              >
                <IconGhost className="size-4" />
                {t("chat.newIncognitoChat")}
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        </div>
      </PageHeader>

      <div
        ref={scrollRef}
        tabIndex={-1}
        className="min-h-0 flex-1 [scrollbar-gutter:stable] overflow-y-auto px-4 py-6 outline-none md:px-8 lg:px-24 xl:px-48"
      >
        <div
          ref={contentRef}
          className="mx-auto flex w-full max-w-250 flex-col gap-8 pb-8"
        >
          {messages.length === 0 && !isTyping && historyState === "ready" && (
            <ChatEmptyState
              hasAvailableModels={hasAvailableModels}
              defaultModelName={defaultModelName}
              isConnected={isGatewayRunning}
            />
          )}

          {messages.map((msg) => {
            const mode = displayModeFor(chatDisplay, msg.kind)
            const changes = changesByMessage.get(msg.id)
            const notes = changes && (
              <FileChangeNotes
                key={`${msg.id}-changes`}
                sessionId={activeSessionId}
                changes={changes}
              />
            )
            const compactions = (msg.compactions || msg.notices) && (
              <>
                {msg.compactions?.map((summary) => (
                  <CompactionNote key={summary.id} compaction={summary} />
                ))}
                {msg.notices?.map((text, index) => (
                  <CompactionNotice key={index} text={text} />
                ))}
              </>
            )
            if (mode === "hidden") {
              return notes || compactions ? (
                <Fragment key={msg.id}>
                  {notes}
                  {compactions}
                </Fragment>
              ) : null
            }
            const blockKey = `${activeSessionId}:${blockKeys.get(msg.id)}`
            const expanded = toggledBlocks[blockKey] ?? mode === "expanded"

            return (
              <Fragment key={msg.id}>
                <div className="flex w-full">
                  {msg.role === "assistant" ? (
                    <AssistantMessage
                      content={stripLeakedText(msg.content)}
                      attachments={msg.attachments}
                      kind={msg.kind}
                      modelName={msg.modelName}
                      toolCalls={msg.toolCalls}
                      stopped={msg.stopped}
                      expanded={expanded}
                      onToggleExpanded={() =>
                        setToggledBlocks((prev) => ({
                          ...prev,
                          [blockKey]: !expanded,
                        }))
                      }
                      timestamp={msg.timestamp}
                      canRegenerate={
                        canRewindMessage && msg.id === lastAssistantId
                      }
                      onRegenerate={() => void regenerateLast()}
                    />
                  ) : (
                    <UserMessage
                      content={msg.content}
                      attachments={msg.attachments}
                      timestamp={msg.timestamp}
                      canEdit={
                        canRewindMessage &&
                        lastUserIndex >= 0 &&
                        msg.id === messages[lastUserIndex]?.id
                      }
                      onEdit={() => setEditMessageId(msg.id)}
                      unconfirmed={msg.unconfirmed}
                      onSendAgain={() => void sendAgain(msg.id)}
                    />
                  )}
                </div>
                {notes}
                {compactions}
              </Fragment>
            )
          })}

          <ChatHistoryState historyState={historyState} />

          {isWaiting ? (
            <WaitingNote />
          ) : serverWait ? (
            <TypingIndicator label={t(`chat.serverWait.${serverWait}`)} />
          ) : compaction === "running" ? (
            <TypingIndicator label={t("chat.compaction.running")} />
          ) : (
            isTyping && <TypingIndicator />
          )}
          {compaction === "waiting" && (
            <p role="status" className="text-muted-foreground -mt-4 text-xs">
              {t("chat.compaction.waiting")}
            </p>
          )}
        </div>
      </div>

      <input
        ref={fileInputRef}
        type="file"
        accept={CHAT_ATTACHMENT_ACCEPT}
        multiple
        className="hidden"
        onChange={handleFileSelection}
      />

      <EditUserMessageDialog
        open={editMessage !== null}
        onOpenChange={(open) => {
          if (!open) setEditMessageId(null)
        }}
        initialContent={
          editMessage ? stripAttachmentBlocks(editMessage.content) : ""
        }
        initialAttachments={editMessage?.attachments ?? EMPTY_ATTACHMENTS}
        onSave={async (content, nextAttachments) => {
          const sent = await editLast(content, nextAttachments)
          if (sent) follow()
          else toast.error(t("chat.editNotSent"))
          return sent
        }}
      />

      <IncognitoLeaveDialog />

      {isButtonVisible && <ScrollToEndButton onClick={scrollToEnd} />}

      <ChatComposer
        input={draft.input}
        items={draft.items}
        onInputChange={setDraftInput}
        onAddFiles={() => {
          setChoosingFile(true)
          fileInputRef.current?.click()
        }}
        onPaste={handleComposerPaste}
        onDragEnter={handleComposerDragEnter}
        onDragLeave={handleComposerDragLeave}
        onDragOver={handleComposerDragOver}
        onDrop={handleComposerDrop}
        onRemoveItem={removeDraftItem}
        onSend={() => void handleSend()}
        isSending={isSending}
        onStop={() => {
          stopActiveTurn()
        }}
        isTyping={isTyping}
        isTurnActive={isTurnActive}
        turnRunning={activeSessionRunning}
        onContextDetail={() => {
          void Promise.resolve(
            sendMessage({ content: "/context", attachments: [] }),
          ).then((sent) => sent && follow())
        }}
        onCompact={() => {
          void Promise.resolve(
            sendMessage({ content: "/compact", attachments: [] }),
          ).then((sent) => sent && follow())
        }}
        compaction={compaction}
        inputDisabledReason={inputDisabledReason}
        canSend={canSubmit}
        isDragActive={isDragActive}
        contextUsage={contextUsage}
      />
    </div>
  )
}
