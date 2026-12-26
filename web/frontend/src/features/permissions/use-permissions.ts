import { useQuery, useQueryClient } from "@tanstack/react-query"
import { atom, useAtomValue } from "jotai"
import { useCallback } from "react"

import { getPermissions } from "@/api/permissions"
import { chatAtom } from "@/store/chat"

const KEY = ["permissions"]

/** Questions that the user wants to answer later, on this device. */
export const putOffAtom = atom<ReadonlySet<string>>(new Set<string>())

/** The mode, the open questions, and what the user allowed for the open chat. */
export function usePermissions() {
  const { activeSessionId } = useAtomValue(chatAtom)
  const queryClient = useQueryClient()
  const { data } = useQuery({
    queryKey: [...KEY, activeSessionId],
    queryFn: () => getPermissions(activeSessionId),
    refetchInterval: 2000,
    // The title shows a question also while the user is in another tab.
    refetchIntervalInBackground: true,
    placeholderData: (previous) => previous,
  })
  const refresh = useCallback(
    () => queryClient.invalidateQueries({ queryKey: KEY }),
    [queryClient],
  )
  return { state: data ?? {}, chatId: activeSessionId, refresh }
}
