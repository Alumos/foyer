import { useState } from "react"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { createFileRoute } from "@tanstack/react-router"

import { OrganizePlans } from "@/components/organize-plans"
import { OrganizeRecords } from "@/components/organize-records"
import { Label } from "@/components/ui/label"
import { Switch } from "@/components/ui/switch"
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs"
import { organizeSettingsQuery, setAutoOrganize } from "@/lib/organize"

export const Route = createFileRoute("/organize/films")({ component: Films })

function Films() {
  const [tab, setTab] = useState("plans")

  return (
    <Tabs value={tab} onValueChange={setTab} className="gap-1.5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <TabsList className="max-xl:h-11!">
          <TabsTrigger value="plans">待整理</TabsTrigger>
          <TabsTrigger value="records">记录</TabsTrigger>
        </TabsList>
        <AutoSwitch />
      </div>
      <TabsContent value="plans">
        <OrganizePlans />
      </TabsContent>
      <TabsContent value="records">
        <OrganizeRecords />
      </TabsContent>
    </Tabs>
  )
}

function AutoSwitch() {
  const queryClient = useQueryClient()
  const { data } = useQuery(organizeSettingsQuery)
  const save = useMutation({
    mutationFn: setAutoOrganize,
    onSettled: () =>
      queryClient.invalidateQueries({
        queryKey: organizeSettingsQuery.queryKey,
      }),
  })
  if (!data) return null

  return (
    <Label className="max-xl:min-h-11">
      自动整理
      <Switch
        checked={save.isPending ? save.variables : data.auto}
        disabled={save.isPending}
        onCheckedChange={(auto) => save.mutate(auto)}
      />
    </Label>
  )
}
