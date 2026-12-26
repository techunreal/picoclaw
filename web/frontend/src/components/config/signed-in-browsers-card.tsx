import {
  IconDeviceDesktop,
  IconDeviceMobile,
  IconDeviceTablet,
  IconLogout,
  IconPencil,
} from "@tabler/icons-react"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import dayjs from "dayjs"
import { useState } from "react"
import { useTranslation } from "react-i18next"
import { toast } from "sonner"

import {
  type BrowserSession,
  type SignOutTarget,
  getBrowserSessions,
  includesPicoClawsComputer,
  renameBrowserSession,
  signOutBrowsers,
} from "@/api/browser-sessions"
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog"
import { Button } from "@/components/ui/button"
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card"
import { Input } from "@/components/ui/input"
import { timeAgo } from "@/lib/time-ago"

const QUERY_KEY = ["browser-sessions"]

const DEVICE_ICONS = {
  computer: IconDeviceDesktop,
  phone: IconDeviceMobile,
  tablet: IconDeviceTablet,
}

const kindOf = ({ browser, system }: BrowserSession) => `${browser}, ${system}`
const labelOf = (session: BrowserSession) => session.name || kindOf(session)

function Badge({ children }: { children: string }) {
  return (
    <span className="border-border/60 text-muted-foreground shrink-0 rounded-full border px-2 py-0.5 text-[11px]">
      {children}
    </span>
  )
}

function BrowserRow({
  session,
  maxNameLength,
  openOnThisComputer,
  onSignOut,
}: {
  session: BrowserSession
  maxNameLength: number
  openOnThisComputer: boolean
  onSignOut: () => void
}) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const [name, setName] = useState<string | null>(null)
  const rename = useMutation({
    mutationFn: (value: string) => renameBrowserSession(session.id, value),
    onSuccess: () => setName(null),
    onError: (error) => toast.error(error.message),
    onSettled: () => queryClient.invalidateQueries({ queryKey: QUERY_KEY }),
  })
  const Icon = DEVICE_ICONS[session.device] ?? IconDeviceDesktop
  const label = labelOf(session)

  return (
    <li className="flex items-center gap-3 py-3">
      <Icon className="text-muted-foreground size-5 shrink-0" />
      <div className="min-w-0 flex-1 space-y-1">
        {name === null ? (
          <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
            <span className="max-w-full truncate text-sm font-medium">
              {label}
            </span>
            {session.current && (
              <Badge>{t("pages.config.browsers.this_browser")}</Badge>
            )}
            {session.this_computer && (
              <Badge>
                {openOnThisComputer
                  ? t("pages.config.browsers.this_computer")
                  : t("pages.config.browsers.picoclaws_computer")}
              </Badge>
            )}
          </div>
        ) : (
          <div className="flex flex-wrap items-center gap-2">
            <Input
              autoFocus
              className="h-9 max-w-64 min-w-0 flex-1"
              value={name}
              maxLength={maxNameLength}
              placeholder={kindOf(session)}
              aria-label={t("pages.config.browsers.name")}
              onChange={(event) => setName(event.target.value)}
              onKeyDown={(event) => {
                if (event.nativeEvent.isComposing) return
                if (event.key === "Enter") rename.mutate(name)
                if (event.key === "Escape") setName(null)
              }}
            />
            <Button
              type="button"
              size="sm"
              className="touch:h-10"
              disabled={rename.isPending}
              onClick={() => rename.mutate(name)}
            >
              {t("common.save")}
            </Button>
            <Button
              type="button"
              size="sm"
              variant="ghost"
              className="touch:h-10"
              onClick={() => setName(null)}
            >
              {t("common.cancel")}
            </Button>
          </div>
        )}
        <p className="text-muted-foreground text-xs">
          {session.name && `${kindOf(session)} · `}
          {session.ip} ·{" "}
          {t("pages.config.browsers.last_used", {
            time: timeAgo(session.last_used_at),
          })}{" "}
          ·{" "}
          <span title={dayjs(session.created_at).format("LLL")}>
            {t("pages.config.browsers.signed_in", {
              time: dayjs(session.created_at).format("ll LT"),
            })}
          </span>
        </p>
      </div>
      {name === null && (
        <div className="flex shrink-0 items-center gap-1">
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            className="touch:size-10"
            onClick={() => setName(session.name)}
            aria-label={t("pages.config.browsers.rename", { name: label })}
            title={t("pages.config.browsers.rename", { name: label })}
          >
            <IconPencil className="size-4" />
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            className="touch:size-10"
            onClick={onSignOut}
            aria-label={t("pages.config.browsers.sign_out_one", {
              name: label,
            })}
            title={t("pages.config.browsers.sign_out_one", { name: label })}
          >
            <IconLogout className="size-4" />
          </Button>
        </div>
      )}
    </li>
  )
}

/** Every change here applies at once, so it is not part of the form. */
export function SignedInBrowsersCard() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const [asked, setAsked] = useState<{
    target: SignOutTarget
    title: string
  } | null>(null)
  const { data, error } = useQuery({
    queryKey: QUERY_KEY,
    queryFn: getBrowserSessions,
    refetchInterval: 10_000,
  })
  const signOut = useMutation({
    mutationFn: signOutBrowsers,
    onSuccess: ({ signed_out }) => {
      if (signed_out) globalThis.location.assign("/launcher-login")
    },
    onError: (reason) => toast.error(reason.message, { duration: 10_000 }),
    onSettled: () => queryClient.invalidateQueries({ queryKey: QUERY_KEY }),
  })
  const sessions = data?.sessions ?? []
  const hasOthers = sessions.length > 1 || Boolean(data?.older_sign_ins_until)

  return (
    <Card size="sm">
      <CardHeader className="border-border border-b">
        <CardTitle>{t("pages.config.browsers.title")}</CardTitle>
        <CardDescription>{t("pages.config.browsers.hint")}</CardDescription>
      </CardHeader>
      <CardContent className="pt-0">
        {!data && (
          <p className="text-muted-foreground py-3 text-sm">
            {error?.message ?? t("labels.loading", "Loading…")}
          </p>
        )}
        {data && (
          <>
            <ul className="divide-border/70 divide-y">
              {sessions.map((session) => (
                <BrowserRow
                  key={session.id}
                  session={session}
                  maxNameLength={data.max_name_length}
                  openOnThisComputer={data.open_on_this_computer}
                  onSignOut={() =>
                    setAsked({
                      target: { id: session.id },
                      title: t("pages.config.browsers.confirm_one", {
                        name: labelOf(session),
                      }),
                    })
                  }
                />
              ))}
              {data.older_sign_ins_until && (
                <li className="space-y-1 py-3">
                  <p className="text-sm font-medium">
                    {t("pages.config.browsers.older_title")}
                  </p>
                  <p className="text-muted-foreground text-xs">
                    {t("pages.config.browsers.older_hint", {
                      date: dayjs(data.older_sign_ins_until).format("ll"),
                    })}
                  </p>
                </li>
              )}
            </ul>
            <div className="border-border/70 flex flex-wrap items-center gap-2 border-t pt-3">
              <p className="text-muted-foreground min-w-56 flex-1 text-xs">
                {data.auto_sign_in
                  ? t("pages.config.browsers.auto_on")
                  : t("pages.config.browsers.auto_off")}
              </p>
              {hasOthers && (
                <Button
                  type="button"
                  variant="outline"
                  className="touch:h-10"
                  disabled={signOut.isPending}
                  onClick={() =>
                    setAsked({
                      target: "others",
                      title: t("pages.config.browsers.confirm_others"),
                    })
                  }
                >
                  {t("pages.config.browsers.sign_out_others")}
                </Button>
              )}
              <Button
                type="button"
                variant="outline"
                className="touch:h-10"
                disabled={signOut.isPending}
                onClick={() =>
                  setAsked({
                    target: "all",
                    title: t("pages.config.browsers.confirm_all"),
                  })
                }
              >
                {t("pages.config.browsers.sign_out_all")}
              </Button>
            </div>
          </>
        )}
      </CardContent>

      <AlertDialog
        open={asked !== null}
        onOpenChange={(open) => {
          if (!open) setAsked(null)
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle className="break-words">
              {asked?.title}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {t("pages.config.browsers.confirm_hint")}
              {asked &&
                data &&
                includesPicoClawsComputer(asked.target, data) &&
                ` ${t("pages.config.browsers.confirm_computer")}`}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t("common.cancel")}</AlertDialogCancel>
            <AlertDialogAction
              onClick={() => {
                if (asked) signOut.mutate(asked.target)
              }}
            >
              {t("header.logout.confirm")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </Card>
  )
}
