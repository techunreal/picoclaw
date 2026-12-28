const DEFAULT_PERCENT = "75"

export interface CompactionForm {
  custom: boolean
  percent: string
}

export function compactionFormOf(percent?: number): CompactionForm {
  return {
    custom: Boolean(percent),
    percent: percent ? String(percent) : DEFAULT_PERCENT,
  }
}

// 0 switches it off, so that the setting for all models counts again.
export function compactionPercent({ custom, percent }: CompactionForm): number {
  if (!custom) return 0
  const value = Math.round(Number(percent)) || Number(DEFAULT_PERCENT)
  return Math.min(Math.max(value, 1), 100)
}
