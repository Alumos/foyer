import { Fragment } from "react"

import {
  Breadcrumb,
  BreadcrumbItem,
  BreadcrumbList,
  BreadcrumbPage,
  BreadcrumbSeparator,
} from "@/components/ui/breadcrumb"
import type { NavItem } from "@/lib/nav"

// 手机上只显示当前页。
export function PageTrail({ trail }: { trail: NavItem[] }) {
  const parents = trail.slice(0, -1)
  const current = trail.at(-1)

  return (
    <Breadcrumb aria-label="路径" className="min-w-0">
      <BreadcrumbList className="flex-nowrap">
        {parents.map((item) => (
          <Fragment key={item.label}>
            <BreadcrumbItem className="shrink-0 max-md:hidden">
              {item.label}
            </BreadcrumbItem>
            <BreadcrumbSeparator className="max-md:hidden" />
          </Fragment>
        ))}
        {current && (
          <BreadcrumbItem className="min-w-0">
            <BreadcrumbPage className="truncate font-medium">
              {current.label}
            </BreadcrumbPage>
          </BreadcrumbItem>
        )}
      </BreadcrumbList>
    </Breadcrumb>
  )
}
