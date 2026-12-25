import type { TFunction } from "i18next"
import { toast } from "sonner"

import { restartGateway } from "@/api/gateway"
import { restartLauncherAndFollow } from "@/lib/launcher-restart"
import { refreshGatewayState } from "@/store"

export function showRestartRequiredToast(t: TFunction, name: string) {
  toast.warning(t("common.restartRequiredTitle"), {
    description: t("common.restartRequiredDesc", { name }),
    duration: 15000,
    action: {
      label: t("common.restartNow", "Restart now"),
      onClick: () => {
        void restartLauncherAndFollow(t)
      },
    },
  })
}

export function showGatewayRestartRequiredToast(t: TFunction, name: string) {
  toast.warning(t("common.restartRequiredTitle", "Gateway restart required"), {
    description: t(
      "common.restartRequiredDesc",
      "The latest {{name}} configuration has been saved. Restart the gateway for it to take effect.",
      { name },
    ),
    duration: 20000,
    action: {
      label: t("common.restartNow", "Restart now"),
      onClick: () => {
        void restartGateway()
          .then(async () => {
            await refreshGatewayState({ force: true })
            toast.info(
              t(
                "common.gatewayRestarting",
                "Gateway restarted. The new settings are active.",
              ),
            )
          })
          .catch((error) => {
            toast.error(
              error instanceof Error
                ? error.message
                : t(
                    "common.gatewayRestartFailed",
                    "Could not restart the gateway.",
                  ),
            )
          })
      },
    },
  })
}

export function showSaveSuccessOrRestartToast(
  t: TFunction,
  savedMessage: string,
  name: string,
  restartRequired: boolean,
) {
  if (restartRequired) {
    showRestartRequiredToast(t, name)
    return
  }
  toast.success(savedMessage)
}
