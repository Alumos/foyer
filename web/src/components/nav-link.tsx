import { Link, type LinkProps } from "@tanstack/react-router"

// 首页只在完全匹配时算当前页，否则每个页面都会点亮它。
export function NavLink({
  to,
  ...props
}: LinkProps & { onClick?: () => void }) {
  return <Link to={to} activeOptions={{ exact: to === "/" }} {...props} />
}
