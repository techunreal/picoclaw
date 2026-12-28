import { useTranslation } from "react-i18next"

import { Field, SwitchCardField } from "@/components/shared-form"
import { Input } from "@/components/ui/input"

import type { CompactionForm } from "./compaction-form"

export function CompactionField({
  value,
  onChange,
}: {
  value: CompactionForm
  onChange: (value: CompactionForm) => void
}) {
  const { t } = useTranslation()
  return (
    <>
      <SwitchCardField
        label={t("models.field.customCompaction")}
        hint={t("models.field.customCompactionHint")}
        checked={value.custom}
        onCheckedChange={(custom) => onChange({ ...value, custom })}
        ariaLabel={t("models.field.customCompaction")}
      />
      {value.custom && (
        <Field
          label={t("models.field.compactionPercent")}
          hint={t("models.field.compactionPercentHint")}
        >
          <Input
            type="number"
            min={1}
            max={100}
            value={value.percent}
            onChange={(e) => onChange({ ...value, percent: e.target.value })}
            aria-label={t("models.field.compactionPercent")}
          />
        </Field>
      )}
    </>
  )
}
