import { fireEvent, render, screen } from '@testing-library/react'
import { describe, it, expect, vi } from 'vitest'
import NotificationPopover from './NotificationPopover'
import type { NotificationItem } from '../api/types'
import styles from './NotificationBell.module.css'

function item(type: string): NotificationItem {
  return {
    id: 'n-1',
    instanceId: '0f0e0d0c-0000-0000-0000-000000000001',
    workflowName: 'gathering-wf',
    type,
    read: false,
    dismissed: false,
    createdAt: new Date().toISOString(),
  }
}

function renderWith(items: NotificationItem[]) {
  return render(
    <NotificationPopover
      items={items}
      dismissedItems={[]}
      showDismissed={false}
      hasMoreDismissed={false}
      onItemClick={vi.fn()}
      onDismiss={vi.fn()}
      onShowDismissed={vi.fn()}
      onLoadMore={vi.fn()}
    />,
  )
}

describe('NotificationPopover — conflict_resolution', () => {
  it('renders a distinct icon for a gather conflict-resolution notification', () => {
    renderWith([item('conflict_resolution')])
    expect(screen.getByText('⇄')).toBeInTheDocument()
    expect(screen.getByText(/gathering-wf/)).toBeInTheDocument()
  })

  it('still falls back to the bell for unknown types', () => {
    renderWith([item('something_new')])
    expect(screen.getByText('🔔')).toBeInTheDocument()
  })
})

const ZERO_ID = '00000000-0000-0000-0000-000000000000'
const MESSAGE = '12 workspaces will be deleted'

function notice(overrides: Partial<NotificationItem> = {}): NotificationItem {
  return { ...item('workspaces_expiring'), instanceId: ZERO_ID, message: MESSAGE, ...overrides }
}

describe.each(['active', 'dismissed'] as const)('NotificationPopover — %s list', (list) => {
  function renderList(n: NotificationItem) {
    const onItemClick = vi.fn()
    const onDismiss = vi.fn()
    render(
      <NotificationPopover
        items={list === 'active' ? [n] : []}
        dismissedItems={list === 'dismissed' ? [{ ...n, dismissed: true }] : []}
        showDismissed={list === 'dismissed'}
        hasMoreDismissed={false}
        onItemClick={onItemClick}
        onDismiss={onDismiss}
        onShowDismissed={vi.fn()}
        onLoadMore={vi.fn()}
      />,
    )
    const row = screen.getByText(/gathering-wf/).closest(`.${styles.item}`) as HTMLElement
    return { row, onItemClick, onDismiss }
  }

  it('shows the message and no run id for a notification with the zero instance id', () => {
    const { row, onItemClick } = renderList(notice())
    expect(screen.getByText(MESSAGE)).toHaveClass(styles.itemMessage)
    expect(row).not.toHaveTextContent('00000000')
    expect(row).toHaveClass(styles.itemStatic)
    fireEvent.click(row)
    expect(onItemClick).not.toHaveBeenCalled()
  })

  it.each([
    ['empty', ''],
    ['absent', undefined],
  ])('treats an %s instance id as no instance', (_, instanceId) => {
    const { row, onItemClick } = renderList(notice({ instanceId: instanceId as string }))
    expect(screen.getByText(MESSAGE)).toBeInTheDocument()
    expect(row).toHaveClass(styles.itemStatic)
    fireEvent.click(row)
    expect(onItemClick).not.toHaveBeenCalled()
  })

  it.each([
    ['absent', undefined],
    ['empty', ''],
  ])('shows the short id and opens the run when the message is %s', (_, message) => {
    const { row, onItemClick } = renderList(
      notice({ instanceId: '0f0e0d0c-0000-0000-0000-000000000001', message }),
    )
    expect(row).toHaveTextContent('0f0e0d0c')
    expect(row).not.toHaveClass(styles.itemStatic)
    expect(row.querySelector(`.${styles.itemMessage}`)).toBeNull()
    fireEvent.click(row)
    expect(onItemClick).toHaveBeenCalledExactlyOnceWith('0f0e0d0c-0000-0000-0000-000000000001')
  })

  it('shows both the message and the short id when a run has a message', () => {
    const { row } = renderList(notice({ instanceId: '0f0e0d0c-0000-0000-0000-000000000001' }))
    expect(row).toHaveTextContent(MESSAGE)
    expect(row).toHaveTextContent('0f0e0d0c')
  })
})

describe('NotificationPopover — row controls', () => {
  it('dismisses a notification that has no instance', () => {
    const onDismiss = vi.fn()
    const onItemClick = vi.fn()
    render(
      <NotificationPopover
        items={[notice()]}
        dismissedItems={[]}
        showDismissed={false}
        hasMoreDismissed={false}
        onItemClick={onItemClick}
        onDismiss={onDismiss}
        onShowDismissed={vi.fn()}
        onLoadMore={vi.fn()}
      />,
    )
    fireEvent.click(screen.getByRole('button', { name: 'Dismiss notification' }))
    expect(onDismiss).toHaveBeenCalledExactlyOnceWith(expect.anything(), 'n-1')
    expect(onItemClick).not.toHaveBeenCalled()
  })

  it('keeps dismissed rows faded, with no dismiss button or unread dot', () => {
    const { container } = render(
      <NotificationPopover
        items={[]}
        dismissedItems={[notice({ dismissed: true })]}
        showDismissed
        hasMoreDismissed={false}
        onItemClick={vi.fn()}
        onDismiss={vi.fn()}
        onShowDismissed={vi.fn()}
        onLoadMore={vi.fn()}
      />,
    )
    expect(container.querySelector(`.${styles.item}`)).toHaveStyle({ opacity: '0.6' })
    expect(screen.queryByRole('button', { name: 'Dismiss notification' })).toBeNull()
    expect(container.querySelector(`.${styles.unreadDot}`)).toBeNull()
  })
})
