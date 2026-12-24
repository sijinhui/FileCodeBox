export function mountGlass(
  root: HTMLElement,
  setLocalWallpaper: (url: string) => void,
  onTheme: (dark: boolean) => void
): {
  resetWall: () => void
  layout: () => void
  showWall: () => void
  say: (message: string) => void
  expand: () => void
  destroy: () => void
}
