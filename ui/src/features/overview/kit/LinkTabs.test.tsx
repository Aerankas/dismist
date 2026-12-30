import { describe, expect, it, vi } from 'vitest'
import { act, render, screen } from '@testing-library/react'
import { Outlet, RouterProvider, createMemoryHistory, createRootRoute, createRoute, createRouter } from '@tanstack/react-router'
import { LinkTabs, type TabItem } from './LinkTabs'

function makeTestRouter(initialPath: string, getClassName: () => string) {
  const items: TabItem[] = [
    { label: 'Overview', to: '/ap', exact: true },
    { label: 'Settings', to: '/ap/settings' },
  ]
  const root = createRootRoute({
    component: () => (
      <div>
        <LinkTabs items={items} label="AP sections" className={getClassName()} />
        <Outlet />
      </div>
    ),
  })
  const overview = createRoute({ getParentRoute: () => root, path: '/ap', component: () => <div>overview</div> })
  const settings = createRoute({ getParentRoute: () => root, path: '/ap/settings', component: () => <div>settings</div> })
  const router = createRouter({
    routeTree: root.addChildren([overview, settings]),
    history: createMemoryHistory({ initialEntries: [initialPath] }),
  })
  return router
}

describe('LinkTabs', () => {
  it('scrolls only the tab strip horizontally on pathname change, never via scrollIntoView or unchanged re-renders', async () => {
    const scrollIntoViewSpy = vi.fn()
    const origScrollIntoView = HTMLElement.prototype.scrollIntoView
    HTMLElement.prototype.scrollIntoView = scrollIntoViewSpy
    try {
      let cls = 'v1'
      const router = makeTestRouter('/ap/settings', () => cls)
      await router.load()
      const { container, rerender } = render(<RouterProvider router={router as never} />)
      await screen.findByText('settings')

      const strip = container.querySelector('nav > div') as HTMLDivElement
      const settingsLink = screen.getByRole('link', { name: 'Settings' })
      Object.defineProperty(strip, 'scrollWidth', { value: 600, configurable: true })
      Object.defineProperty(strip, 'clientWidth', { value: 200, configurable: true })
      Object.defineProperty(settingsLink, 'offsetLeft', { value: 300, configurable: true })
      Object.defineProperty(settingsLink, 'offsetWidth', { value: 80, configurable: true })
      const scrollToSpy = vi.fn()
      strip.scrollTo = scrollToSpy

      expect(scrollIntoViewSpy).not.toHaveBeenCalled()

      // Re-rendering with the same pathname must not scroll again.
      cls = 'v2'
      rerender(<RouterProvider router={router as never} />)
      expect(scrollIntoViewSpy).not.toHaveBeenCalled()
      expect(scrollToSpy).not.toHaveBeenCalled()

      // Changing pathname horizontally scrolls the overflowing strip.
      await act(async () => {
        await router.navigate({ to: '/ap' as never })
      })
      const overviewLink = screen.getByRole('link', { name: 'Overview' })
      Object.defineProperty(overviewLink, 'offsetLeft', { value: 20, configurable: true })
      Object.defineProperty(overviewLink, 'offsetWidth', { value: 80, configurable: true })
      await act(async () => {
        await router.navigate({ to: '/ap/settings' as never })
      })

      expect(scrollIntoViewSpy).not.toHaveBeenCalled()
      expect(scrollToSpy).toHaveBeenCalledWith({ left: 240, behavior: 'instant' })
    } finally {
      HTMLElement.prototype.scrollIntoView = origScrollIntoView
    }
  })
})
