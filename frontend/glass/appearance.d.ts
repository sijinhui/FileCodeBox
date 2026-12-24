export function mountGlass(
  root: HTMLElement,
  closeCard: (focus?: boolean) => void,
  onTheme: (dark: boolean) => void
): {
  setCustom: (custom: boolean) => void
  resetWall: () => void
  layout: () => void
  showWall: () => void
  say: (message: string) => void
  expand: () => void
  destroy: () => void
}
