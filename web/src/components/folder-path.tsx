import { Fragment } from "react"

import {
  Breadcrumb,
  BreadcrumbItem,
  BreadcrumbLink,
  BreadcrumbList,
  BreadcrumbPage,
  BreadcrumbSeparator,
} from "@/components/ui/breadcrumb"
import { rootDir, type Folder } from "@/lib/files"

/** 从根目录到当前目录的路径，path 不含根目录。 */
export function FolderPath({
  path,
  onOpen,
}: {
  path: Folder[]
  onOpen: (id: string) => void
}) {
  const folders = [{ id: rootDir, name: "全部文件" }, ...path]

  return (
    <Breadcrumb aria-label="网盘路径" className="min-w-0">
      <BreadcrumbList>
        {folders.map(({ id, name }, index) => (
          <Fragment key={id}>
            {index > 0 && <BreadcrumbSeparator />}
            <BreadcrumbItem className="max-xl:min-h-11">
              {index === folders.length - 1 ? (
                <BreadcrumbPage className="break-all">{name}</BreadcrumbPage>
              ) : (
                <BreadcrumbLink
                  render={<button type="button" onClick={() => onOpen(id)} />}
                  className="text-left break-all"
                >
                  {name}
                </BreadcrumbLink>
              )}
            </BreadcrumbItem>
          </Fragment>
        ))}
      </BreadcrumbList>
    </Breadcrumb>
  )
}
