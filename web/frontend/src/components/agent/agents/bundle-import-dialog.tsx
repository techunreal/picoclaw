import { IconAlertTriangle, IconUpload } from "@tabler/icons-react"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { type ReactNode, useState } from "react"
import { useTranslation } from "react-i18next"
import { toast } from "sonner"

import {
  type AgentBundleChoice,
  type AgentBundlePreview,
  type AgentBundleTarget,
  importAgentBundle,
  inspectAgentBundle,
} from "@/api/agents"
import {
  bundleGrants,
  bundleRequests,
  initialBundleChoice,
  toggleItem,
} from "@/components/agent/agents/bundle-import-utils"
import { agentErrorMessage } from "@/components/agent/agents/use-agents-page"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { showSaveSuccessOrRestartToast } from "@/lib/restart-required"

function formatSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
}

function Warning({ title, items }: { title: string; items: string[] }) {
  if (items.length === 0) return null
  return (
    <div
      role="alert"
      aria-label={title}
      className="flex items-start gap-2 rounded-xl border border-amber-500/50 bg-amber-500/10 p-3 text-sm"
    >
      <IconAlertTriangle className="mt-0.5 size-4 shrink-0 text-amber-600 dark:text-amber-400" />
      <div>
        <p className="font-medium">{title}</p>
        <ul className="mt-1 list-disc pl-4 text-xs">
          {items.map((item) => (
            <li key={item}>{item}</li>
          ))}
        </ul>
      </div>
    </div>
  )
}

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="flex flex-col gap-1.5">
      <h3 className="text-sm font-semibold">{title}</h3>
      <div className="flex flex-col gap-1.5 text-sm">{children}</div>
    </section>
  )
}

function Hint({ children }: { children: ReactNode }) {
  return <p className="text-muted-foreground text-xs break-words">{children}</p>
}

interface BundlePreviewDetailsProps {
  preview: AgentBundlePreview
  choice: AgentBundleChoice
  onChange: (choice: AgentBundleChoice) => void
  disabled?: boolean
}

export function BundlePreviewDetails({
  preview,
  choice,
  onChange,
  disabled,
}: BundlePreviewDetailsProps) {
  const { t } = useTranslation()
  const requests = bundleRequests(preview)
  const grants = bundleGrants(preview, choice)

  const requested: string[] = []
  if (requests.allTools) requested.push(t("agents.bundleWarningAllTools"))
  if (requests.commandTools.length > 0) {
    requested.push(
      t("agents.bundleWarningCommands", {
        tools: requests.commandTools.join(", "),
      }),
    )
  }
  if (requests.allAgents) requested.push(t("agents.bundleWarningAllAgents"))
  if (requests.mainAgent) requested.push(t("agents.bundleWarningMain"))

  const granted: string[] = []
  if (grants.allTools) granted.push(t("agents.bundleGrantAllTools"))
  if (grants.commandTools.length > 0) {
    granted.push(
      t("agents.bundleGrantCommands", {
        tools: grants.commandTools.join(", "),
      }),
    )
  }
  if (grants.agents.length > 0) {
    granted.push(
      t("agents.bundleGrantAgents", { agents: grants.agents.join(", ") }),
    )
  }

  const targetNote = (target: AgentBundleTarget): string => {
    if (target.all) return t("agents.bundleTargetAll")
    const notes: string[] = []
    if (!target.exists) return t("agents.bundleTargetMissing")
    if (target.main) notes.push(t("agents.bundleTargetMain"))
    else notes.push(t("agents.bundleTargetLocal", { name: target.name }))
    if (target.runs_commands) notes.push(t("agents.bundleTargetCommands"))
    return notes.join(", ")
  }

  return (
    <div className="flex flex-col gap-4">
      <Warning title={t("agents.bundleWarningTitle")} items={requested} />

      <dl className="grid grid-cols-[6rem_1fr] gap-x-3 gap-y-1 rounded-xl border p-3 text-sm">
        <dt className="text-muted-foreground">{t("agents.bundleAgent")}</dt>
        <dd className="min-w-0 break-words">
          {preview.name} <span className="font-mono">({preview.id})</span>
        </dd>
        <dt className="text-muted-foreground">{t("agents.bundleFiles")}</dt>
        <dd>
          {t("agents.bundleFilesValue", {
            count: preview.files,
            size: formatSize(preview.bytes),
          })}
        </dd>
        <dt className="text-muted-foreground">{t("agents.bundleModel")}</dt>
        <dd className="min-w-0 break-words">
          {preview.model_source === "global"
            ? t("agents.bundleModelDefault", { model: preview.model || "—" })
            : preview.model}
          {preview.missing_models.length > 0 && (
            <Hint>
              {t("agents.bundleModelMissing", {
                models: preview.missing_models.join(", "),
              })}
            </Hint>
          )}
          {preview.unknown_file_model && (
            <Hint>
              {t("agents.bundleModelUnknownFile", {
                model: preview.unknown_file_model,
              })}
            </Hint>
          )}
        </dd>
      </dl>

      <Section title={t("agents.bundleTools")}>
        {preview.all_tools ? (
          <>
            <label className="flex items-start gap-2">
              <input
                type="radio"
                name="bundle-tools"
                className="accent-primary mt-1 size-4"
                checked={!choice.allTools}
                onChange={() => onChange({ ...choice, allTools: false })}
                disabled={disabled}
              />
              <span>
                {t("agents.bundleSafeTools")}
                <Hint>{preview.default_tools.join(", ")}</Hint>
              </span>
            </label>
            <label className="flex items-start gap-2">
              <input
                type="radio"
                name="bundle-tools"
                className="accent-primary mt-1 size-4"
                checked={choice.allTools}
                onChange={() => onChange({ ...choice, allTools: true })}
                disabled={disabled}
              />
              <span>{t("agents.bundleAllTools")}</span>
            </label>
          </>
        ) : preview.tools.length === 0 ? (
          <Hint>{t("agents.bundleNoTools")}</Hint>
        ) : (
          <div className="grid max-h-44 grid-cols-1 gap-1.5 overflow-auto rounded-md border p-2 sm:grid-cols-2">
            {preview.tools.map((name) => (
              <label key={name} className="flex items-start gap-2">
                <input
                  type="checkbox"
                  className="accent-primary mt-1 size-4"
                  checked={choice.tools.includes(name)}
                  onChange={(event) =>
                    onChange({
                      ...choice,
                      tools: toggleItem(
                        choice.tools,
                        name,
                        event.target.checked,
                      ),
                    })
                  }
                  disabled={disabled}
                />
                <span className="min-w-0 break-words">
                  {name}
                  {preview.command_tools.includes(name) && (
                    <span className="text-amber-700 dark:text-amber-400">
                      {" — "}
                      {t("agents.bundleCommandTool")}
                    </span>
                  )}
                </span>
              </label>
            ))}
          </div>
        )}
      </Section>

      <Section title={t("agents.bundleTargets")}>
        {!preview.subagents_enabled && (
          <Hint>{t("agents.bundleSubagentsOff")}</Hint>
        )}
        {preview.allow_agents.length === 0 && (
          <Hint>{t("agents.bundleTargetsNone")}</Hint>
        )}
        {preview.allow_agents.map((target) => (
          <label key={target.id} className="flex items-start gap-2">
            <input
              type="checkbox"
              className="accent-primary mt-1 size-4"
              checked={choice.allowAgents.includes(target.id)}
              onChange={(event) =>
                onChange({
                  ...choice,
                  allowAgents: toggleItem(
                    choice.allowAgents,
                    target.id,
                    event.target.checked,
                  ),
                })
              }
              disabled={disabled || !target.exists}
            />
            <span className="min-w-0 break-words">
              <span className="font-mono">{target.id}</span>
              <span className="text-muted-foreground">
                {" — "}
                {targetNote(target)}
              </span>
            </span>
          </label>
        ))}
      </Section>

      <Section title={t("agents.bundleSkills")}>
        <Hint>
          {preview.all_skills
            ? t("agents.bundleSkillsAll")
            : preview.skills.join(", ") || t("agents.bundleSkillsNone")}
        </Hint>
        {preview.bundled_skills.length > 0 && (
          <Hint>
            {t("agents.bundleSkillsBundled", {
              skills: preview.bundled_skills.join(", "),
            })}
          </Hint>
        )}
        {preview.dropped_skills.length > 0 && (
          <Hint>
            {t("agents.bundleSkillsDropped", {
              skills: preview.dropped_skills.join(", "),
            })}
          </Hint>
        )}
      </Section>

      <Section title={t("agents.bundleMcp")}>
        <Hint>
          {preview.all_mcp_servers
            ? t("agents.bundleMcpAll")
            : preview.mcp_servers.join(", ") || t("agents.bundleMcpNone")}
        </Hint>
      </Section>

      <Warning title={t("agents.bundleGrantTitle")} items={granted} />
    </div>
  )
}

interface BundleImportDialogProps {
  file: File
  onClose: () => void
}

export function BundleImportDialog({ file, onClose }: BundleImportDialogProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const [edited, setEdited] = useState<AgentBundleChoice | null>(null)

  const inspection = useQuery({
    queryKey: ["agent-bundle", file.name, file.size, file.lastModified],
    queryFn: () => inspectAgentBundle(file),
    gcTime: 0,
    staleTime: Infinity,
    retry: false,
  })
  const preview = inspection.data
  const choice = edited ?? (preview ? initialBundleChoice(preview) : null)

  const importMutation = useMutation({
    mutationFn: (values: {
      preview: AgentBundlePreview
      choice: AgentBundleChoice
    }) => importAgentBundle(file, values.preview, values.choice),
    onSuccess: (result) => {
      showSaveSuccessOrRestartToast(
        t,
        t("agents.importAgentSuccess", { id: result.agent }),
        t("agents.title"),
        Boolean(result.restart_required),
      )
      if (result.renamed) {
        toast.info(t("agents.importRenamed", { id: result.agent }))
      }
      void queryClient.invalidateQueries({ queryKey: ["agents"] })
      void queryClient.invalidateQueries({ queryKey: ["sidebar-agents"] })
      onClose()
    },
  })

  const error = inspection.error
    ? agentErrorMessage(inspection.error, t("agents.bundleReadFailed"))
    : importMutation.error
      ? agentErrorMessage(importMutation.error, t("agents.importAgentFailed"))
      : null

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !importMutation.isPending) onClose()
      }}
    >
      <DialogContent className="max-h-[90vh] overflow-y-auto sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>{t("agents.bundleTitle")}</DialogTitle>
          <DialogDescription>{t("agents.bundleDescription")}</DialogDescription>
        </DialogHeader>

        {inspection.isLoading && (
          <p className="text-muted-foreground text-sm">
            {t("agents.bundleReading")}
          </p>
        )}
        {preview && choice && (
          <BundlePreviewDetails
            preview={preview}
            choice={choice}
            onChange={setEdited}
            disabled={importMutation.isPending}
          />
        )}
        {error && (
          <div
            role="alert"
            className="border-destructive/30 bg-destructive/5 text-destructive flex items-start gap-2 rounded-xl border p-3 text-sm"
          >
            <IconAlertTriangle className="mt-0.5 size-4 shrink-0" />
            <span>{error}</span>
          </div>
        )}

        <DialogFooter>
          <Button
            type="button"
            variant="ghost"
            onClick={onClose}
            disabled={importMutation.isPending}
          >
            {t("common.cancel")}
          </Button>
          <Button
            type="button"
            className="gap-1.5"
            onClick={() => {
              if (preview && choice) importMutation.mutate({ preview, choice })
            }}
            disabled={!preview || importMutation.isPending}
          >
            <IconUpload className="size-4" />
            {importMutation.isPending
              ? t("agents.bundleImporting")
              : t("agents.bundleConfirm")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
