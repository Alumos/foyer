import { MonitorIcon, MoonIcon, SunIcon } from "lucide-react"

import { useTheme } from "@/components/theme-provider"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import {
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
} from "@/components/ui/sidebar"

const themes = {
  system: { label: "跟随系统", icon: MonitorIcon },
  light: { label: "浅色", icon: SunIcon },
  dark: { label: "深色", icon: MoonIcon },
}

export function ThemeMenu() {
  const { theme, setTheme } = useTheme()
  const Current = themes[theme].icon

  return (
    <SidebarMenu>
      <SidebarMenuItem>
        <DropdownMenu>
          <DropdownMenuTrigger
            render={
              <SidebarMenuButton
                aria-label="外观"
                className="h-9 max-xl:h-11"
              />
            }
          >
            <Current />
            <span>{themes[theme].label}</span>
          </DropdownMenuTrigger>
          <DropdownMenuContent side="top" align="start">
            <DropdownMenuRadioGroup value={theme} onValueChange={setTheme}>
              {Object.entries(themes).map(([value, { label, icon: Icon }]) => (
                <DropdownMenuRadioItem key={value} value={value}>
                  <Icon />
                  {label}
                </DropdownMenuRadioItem>
              ))}
            </DropdownMenuRadioGroup>
          </DropdownMenuContent>
        </DropdownMenu>
      </SidebarMenuItem>
    </SidebarMenu>
  )
}
