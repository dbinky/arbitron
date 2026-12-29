import type { NotificationItem } from '../api/types'
import { relativeTime } from '../utils/time'
import styles from './NotificationBell.module.css'

/** Map notification type to a compact icon. */
function typeIcon(type: string): string {
  switch (type) {
    case 'failed':
      return '⚠'
    case 'completed':
      return '✓'
    case 'needs_interaction':
      return '💬'
    case 'conflict_resolution':
      return '⇄'
    default:
      return '🔔'
  }
}

/** Return the first 8 characters of an instance ID for display. */
function shortId(id: string): string {
  return id.slice(0, 8)
}

/** The instance id the server sends for a notification about no run. */
const NO_INSTANCE_ID = '00000000-0000-0000-0000-000000000000'

interface NotificationRowProps {
  item: NotificationItem
  onItemClick: (instanceId: string) => void
  /** Omitted for dismissed rows, which are faded and offer no controls. */
  onDismiss?: (e: React.MouseEvent, id: string) => void
}

function NotificationRow({ item, onItemClick, onDismiss }: NotificationRowProps) {
  const hasInstance = !!item.instanceId && item.instanceId !== NO_INSTANCE_ID

  return (
    <div
      className={hasInstance ? styles.item : `${styles.item} ${styles.itemStatic}`}
      style={onDismiss ? undefined : { opacity: 0.6 }}
      onClick={hasInstance ? () => onItemClick(item.instanceId) : undefined}
    >
      <span className={styles.itemIcon}>{typeIcon(item.type)}</span>
      <div className={styles.itemBody}>
        <div className={styles.itemWorkflow}>
          {item.workflowName}{' '}
          {hasInstance && (
            <span className={styles.itemMeta}>{shortId(item.instanceId)}</span>
          )}
        </div>
        {item.message && <div className={styles.itemMessage}>{item.message}</div>}
        <div className={styles.itemMeta}>{relativeTime(item.createdAt)}</div>
      </div>
      {onDismiss && (
        <>
          {!item.read && <span className={styles.unreadDot} />}
          <button
            className={styles.dismissButton}
            title="Dismiss"
            aria-label="Dismiss notification"
            onClick={(e) => onDismiss(e, item.id)}
          >
            &times;
          </button>
        </>
      )}
    </div>
  )
}

interface NotificationPopoverProps {
  items: NotificationItem[]
  dismissedItems: NotificationItem[]
  showDismissed: boolean
  hasMoreDismissed: boolean
  onItemClick: (instanceId: string) => void
  onDismiss: (e: React.MouseEvent, id: string) => void
  onShowDismissed: () => void
  onLoadMore: () => void
}

export default function NotificationPopover({
  items,
  dismissedItems,
  showDismissed,
  hasMoreDismissed,
  onItemClick,
  onDismiss,
  onShowDismissed,
  onLoadMore,
}: NotificationPopoverProps) {
  return (
    <div className={styles.popover}>
      <div className={styles.header}>
        <span>Notifications</span>
      </div>

      <div className={styles.list}>
        {items.length === 0 && !showDismissed && (
          <div className={styles.empty}>No notifications</div>
        )}

        {items.map((n) => (
          <NotificationRow
            key={n.id}
            item={n}
            onItemClick={onItemClick}
            onDismiss={onDismiss}
          />
        ))}

        {showDismissed &&
          dismissedItems.map((n) => (
            <NotificationRow key={n.id} item={n} onItemClick={onItemClick} />
          ))}
      </div>

      <div className={styles.footer}>
        {!showDismissed ? (
          <button
            className={styles.footerLink}
            onClick={onShowDismissed}
          >
            Show dismissed
          </button>
        ) : hasMoreDismissed ? (
          <button
            className={styles.footerLink}
            onClick={onLoadMore}
          >
            Load more
          </button>
        ) : (
          <span className={styles.footerLink} style={{ cursor: 'default', opacity: 0.5 }}>
            {dismissedItems.length === 0 ? 'No dismissed notifications' : 'All loaded'}
          </span>
        )}
      </div>
    </div>
  )
}
