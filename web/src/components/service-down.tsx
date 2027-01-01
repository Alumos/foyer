import { CircleAlertIcon } from "lucide-react"

import { Alert, AlertTitle } from "@/components/ui/alert"

export function ServiceDown() {
  return (
    <Alert variant="destructive" className="max-w-xl">
      <CircleAlertIcon />
      <AlertTitle>连不上 Foyer 服务</AlertTitle>
    </Alert>
  )
}
