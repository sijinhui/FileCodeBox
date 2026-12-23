export function mountGlass(
  root: HTMLElement,
  background: string,
  onTheme: (dark: boolean) => void
): {
  background: (url: string) => void
  say: (message: string) => void
  expand: () => void
  destroy: () => void
}
