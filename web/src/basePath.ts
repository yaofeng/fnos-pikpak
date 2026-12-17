// basePathFromPathname turns the document pathname into the mount point every
// API and asset URL is resolved against. The gateway path and the desktop
// local-server path (/p/<random>/) both work without any injected API base.
export function basePathFromPathname(pathname: string): string {
  return pathname.replace(/\/index\.html$/, '').replace(/\/+$/, '')
}

export const basePath: string = (() => {
  // No window outside the browser (unit tests, prerendering): requests then
  // resolve against the server root.
  if (typeof window === 'undefined') return ''
  return basePathFromPathname(window.location.pathname)
})()