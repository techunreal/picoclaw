import { IconChevronDown, IconShieldQuestion } from "@tabler/icons-react"
import { useMutation } from "@tanstack/react-query"
import { useAtom } from "jotai"
import { type ReactNode, useEffect, useRef, useState } from "react"
import { useTranslation } from "react-i18next"
import { toast } from "sonner"

import {
  type PermissionDecision,
  type PermissionKind,
  type PermissionQuestion,
  type PermissionState,
  answerPermissionQuestion,
} from "@/api/permissions"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { switchChatSession } from "@/features/chat/controller"
import {
  extraKinds,
  isQuestionOf,
  pageTitle,
  questionToShow,
  webChatOf,
} from "@/features/permissions/questions"
import {
  putOffAtom,
  usePermissions,
} from "@/features/permissions/use-permissions"
import { visibleText } from "@/lib/visible-text"

/** Buttons work only after this time: the user may be typing or clicking elsewhere. */
const READY_AFTER_MS = 600

/**
 * Stands above every page while questions wait that this device has put off. It takes a
 * place of its own, so it covers nothing.
 */
export function WaitingBar() {
  const { t } = useTranslation()
  const { state } = usePermissions()
  const [putOff, setPutOff] = useAtom(putOffAtom)
  const questions = state.questions ?? []
  if (questions.length === 0 || questionToShow(questions, putOff)) return null

  return (
    <div className="border-border/60 bg-muted/40 flex shrink-0 justify-center border-b px-3 py-1.5">
      <Button
        type="button"
        size="sm"
        className="touch:h-11 h-8 gap-2 rounded-full px-4"
        onClick={() => setPutOff(new Set())}
      >
        <IconShieldQuestion className="size-4" />
        {t("permissions.waiting", { count: questions.length })}
      </Button>
    </div>
  )
}

/** Shows open questions on every page, and their number in the title. */
export function QuestionWindow() {
  const { t } = useTranslation()
  const { state, chatId, refresh } = usePermissions()
  const [putOff, setPutOff] = useAtom(putOffAtom)
  const questions = state.questions ?? []
  const shown = questionToShow(questions, putOff)
  const count = questions.length

  useEffect(() => {
    document.title = pageTitle(count)
    return () => {
      document.title = pageTitle(0)
    }
  }, [count])

  const answer = useMutation({
    mutationFn: (choice: {
      question: PermissionQuestion
      decision: PermissionDecision
      kinds: PermissionKind[]
    }) =>
      answerPermissionQuestion(
        choice.question.id,
        choice.decision,
        choice.kinds,
      ),
    onSuccess: ({ first, decision }) => {
      if (!first) {
        toast.info(
          decision === "deny"
            ? t("permissions.answered_deny")
            : t("permissions.answered_allow"),
        )
      }
    },
    onError: (error) => toast.error(error.message),
    onSettled: () => refresh(),
  })
  // Until the next answer of the server, the answered question is still in the list.
  const answering = answer.variables?.question.id
  const isAnswering =
    answer.isPending || (answer.isSuccess && answering === shown?.id)

  return (
    <>
      {shown && (
        <Question
          key={shown.id}
          question={shown}
          position={questions.indexOf(shown) + 1}
          count={count}
          mode={state.mode}
          isHere={isQuestionOf(shown, chatId)}
          disabled={isAnswering}
          onAnswer={(decision, kinds) =>
            answer.mutate({ question: shown, decision, kinds })
          }
          onLater={() => setPutOff((old) => new Set(old).add(shown.id))}
        />
      )}
    </>
  )
}

/** Says when there is more to read: the end of a long command matters most. */
function Details({ children }: { children: ReactNode }) {
  const { t } = useTranslation()
  const box = useRef<HTMLDListElement>(null)
  const [hasMore, setHasMore] = useState(false)
  useEffect(() => {
    const element = box.current
    if (!element) return
    const check = () =>
      setHasMore(
        element.scrollHeight - element.scrollTop - element.clientHeight > 8,
      )
    check()
    element.addEventListener("scroll", check, { passive: true })
    const observer = new ResizeObserver(check)
    observer.observe(element)
    return () => {
      element.removeEventListener("scroll", check)
      observer.disconnect()
    }
  }, [])

  return (
    <div className="flex min-h-24 flex-1 flex-col">
      <dl
        ref={box}
        className="border-border/60 bg-muted/40 min-h-0 flex-1 space-y-3 overflow-y-auto rounded-lg border p-3"
        tabIndex={0}
      >
        {children}
      </dl>
      {hasMore && (
        <button
          type="button"
          className="touch:min-h-11 mt-1 flex items-center gap-1 self-start text-xs font-medium text-amber-700 dark:text-amber-400"
          onClick={() =>
            box.current?.scrollTo({ top: box.current.scrollHeight })
          }
        >
          <IconChevronDown className="size-3.5" />
          {t("permissions.more_below")}
        </button>
      )}
    </div>
  )
}

function Question({
  question,
  position,
  count,
  mode,
  isHere,
  disabled,
  onAnswer,
  onLater,
}: {
  question: PermissionQuestion
  position: number
  count: number
  mode: PermissionState["mode"]
  isHere: boolean
  disabled: boolean
  onAnswer: (decision: PermissionDecision, kinds: PermissionKind[]) => void
  onLater: () => void
}) {
  const { t } = useTranslation()
  const content = useRef<HTMLDivElement>(null)
  const [isReady, setIsReady] = useState(false)
  const [kinds, setKinds] = useState<PermissionKind[]>([])
  const [isMoreOpen, setIsMoreOpen] = useState(false)
  useEffect(() => {
    const timer = setTimeout(() => setIsReady(true), READY_AFTER_MS)
    return () => clearTimeout(timer)
  }, [])

  const offers = (decision: PermissionDecision) =>
    question.decisions.includes(decision)
  const isWebsite = question.kind === "websites"
  const website = question.fields.find(({ name }) => name === "website")?.value
  const scope = question.action.replace("website", "") // "", "_network", "_computer"
  const agent = question.agent_name || question.agent_id
  const chat = webChatOf(question)
  const button = "touch:min-h-11 h-auto min-h-9 w-full py-2 whitespace-normal"
  const isOff = disabled || !isReady

  return (
    <Dialog open onOpenChange={(open) => !open && onLater()}>
      <DialogContent
        ref={content}
        tabIndex={-1}
        className="flex max-h-[calc(100dvh-2rem)] flex-col gap-4 p-5 sm:max-w-lg"
        // No button gets the focus: Enter that was meant for the chat must not allow
        // anything.
        onOpenAutoFocus={(event) => {
          event.preventDefault()
          content.current?.focus()
        }}
        onInteractOutside={(event) => event.preventDefault()}
      >
        <DialogHeader className="pr-8">
          <DialogTitle className="text-base leading-snug">
            {isWebsite
              ? t(`browserApproval.title${scope}`)
              : t(`permissions.action.${question.action}`, {
                  defaultValue: t("permissions.action.other_tool"),
                })}
          </DialogTitle>
          <DialogDescription className="break-words">
            {isWebsite
              ? t(`browserApproval.description${scope}`, { domain: website })
              : t(`permissions.reason.${question.reason}`)}
          </DialogDescription>
          <p className="text-muted-foreground text-xs">
            {[
              t(
                question.sub_agent
                  ? "permissions.sub_agent"
                  : "permissions.agent",
                {
                  agent,
                },
              ),
              !isHere &&
                t(
                  question.incognito
                    ? "permissions.incognito_chat"
                    : "permissions.other_chat",
                ),
              count > 1 && t("permissions.position", { position, count }),
            ]
              .filter(Boolean)
              .join(" · ")}
            {!isHere && chat && (
              <button
                type="button"
                className="touch:min-h-11 touch:px-2 ml-2 underline underline-offset-2"
                onClick={() => {
                  onLater()
                  void switchChatSession(chat)
                }}
              >
                {t("permissions.open_chat")}
              </button>
            )}
          </p>
        </DialogHeader>

        {!isWebsite && (
          <Details key={question.id}>
            {question.fields.map(({ name, value }) => (
              <div key={name}>
                <dt className="text-muted-foreground text-xs">
                  {t(`permissions.field.${name}`, { defaultValue: name })}
                </dt>
                <dd className="font-mono text-xs [overflow-wrap:anywhere] whitespace-pre-wrap">
                  {visibleText(value)}
                </dd>
              </div>
            ))}
          </Details>
        )}

        <div className="flex shrink-0 flex-col gap-2">
          <Button
            type="button"
            className={button}
            disabled={isOff}
            onClick={() => onAnswer("once", [])}
          >
            {t("permissions.once")}
          </Button>
          {offers("answer") && (
            <Button
              type="button"
              variant="outline"
              className={button}
              disabled={isOff}
              onClick={() => onAnswer("answer", kinds)}
            >
              {t("permissions.answer")}
            </Button>
          )}
          {offers("chat") && (
            <Button
              type="button"
              variant="outline"
              className={button}
              disabled={isOff}
              onClick={() => onAnswer("chat", [])}
            >
              {t("permissions.chat")}
            </Button>
          )}
          {isWebsite && offers("always") && (
            <Button
              type="button"
              variant="outline"
              className={button}
              disabled={isOff}
              onClick={() => onAnswer("always", [])}
            >
              {t("browserApproval.always")}
            </Button>
          )}
          <Button
            type="button"
            variant="ghost"
            className={button}
            disabled={isOff}
            onClick={() => onAnswer("deny", [])}
          >
            {t("permissions.deny")}
          </Button>
        </div>

        {!isWebsite && (offers("answer") || offers("always")) && (
          <div className="border-border/60 shrink-0 border-t pt-2">
            <button
              type="button"
              className="text-muted-foreground touch:min-h-11 flex items-center gap-1 text-xs"
              aria-expanded={isMoreOpen}
              onClick={() => setIsMoreOpen(!isMoreOpen)}
            >
              <IconChevronDown
                className={`size-3.5 transition-transform ${isMoreOpen ? "" : "-rotate-90"}`}
              />
              {t("permissions.more")}
            </button>
            {isMoreOpen && (
              <div className="max-h-40 space-y-3 overflow-y-auto pt-2 text-xs">
                {offers("answer") && (
                  <fieldset className="space-y-1">
                    <legend className="text-muted-foreground">
                      {t("permissions.also")}
                    </legend>
                    {extraKinds(question, mode).map((kind) => (
                      <label
                        key={kind}
                        className="touch:min-h-10 flex items-center gap-2"
                      >
                        <input
                          type="checkbox"
                          className="size-4 shrink-0"
                          checked={kinds.includes(kind)}
                          onChange={(event) =>
                            setKinds((old) =>
                              event.target.checked
                                ? [...old, kind]
                                : old.filter((other) => other !== kind),
                            )
                          }
                        />
                        {t(`permissions.kind.${kind}`)}
                      </label>
                    ))}
                  </fieldset>
                )}
                {offers("always") && (
                  <div className="space-y-1.5">
                    <p className="text-muted-foreground">
                      {t("permissions.always_hint", { agent })}
                    </p>
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      className="touch:min-h-11"
                      disabled={isOff}
                      onClick={() => onAnswer("always", [])}
                    >
                      {t("permissions.always")}
                    </Button>
                  </div>
                )}
              </div>
            )}
          </div>
        )}
      </DialogContent>
    </Dialog>
  )
}
