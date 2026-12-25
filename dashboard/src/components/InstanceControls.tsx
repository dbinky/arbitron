import { useCallback, useId, useState } from 'react'
import type { InstanceState } from '../api/types'
import { api } from '../api/client'
import styles from './InstanceControls.module.css'

interface InstanceControlsProps {
  instanceId: string
  state: InstanceState
  /** Set once the run's workspace has expired: the server refuses to retry it. */
  workspaceExpiredAt?: string
  onAction?: () => void
}

export default function InstanceControls({ instanceId, state, workspaceExpiredAt, onAction }: InstanceControlsProps) {
  const [loading, setLoading] = useState(false)
  const expiredNoteId = useId()

  const exec = useCallback(
    async (action: () => Promise<unknown>) => {
      setLoading(true)
      try {
        await action()
      } catch (err) {
        console.error('Instance action failed:', err)
      } finally {
        // Also after a refusal: the run may have changed under this page, for
        // example its workspace may have expired.
        onAction?.()
        setLoading(false)
      }
    },
    [instanceId, onAction],
  )

  const canPause = state === 'running'
  const canResume = state === 'paused'
  const canCancel = state === 'running' || state === 'paused' || state === 'queued'
  const canRetry = state === 'failed'
  const expired = canRetry && !!workspaceExpiredAt
  const isTerminal = state === 'completed' || state === 'failed' || state === 'cancelled'

  return (
    <div className={styles.controls}>
      {canPause && (
        <button
          className={styles.btn}
          disabled={loading}
          onClick={() => exec(() => api.instances.pause(instanceId))}
        >
          Pause
        </button>
      )}
      {canResume && (
        <button
          className={styles.btnSuccess}
          disabled={loading}
          onClick={() => exec(() => api.instances.resume(instanceId))}
        >
          Resume
        </button>
      )}
      {canCancel && (
        <button
          className={styles.btnDanger}
          disabled={loading}
          onClick={() => exec(() => api.instances.cancel(instanceId))}
        >
          Cancel
        </button>
      )}
      {canRetry && (
        <button
          className={styles.btnSuccess}
          disabled={loading || expired}
          aria-describedby={expired ? expiredNoteId : undefined}
          onClick={() => exec(() => api.instances.retry(instanceId))}
        >
          Retry
        </button>
      )}
      {expired && (
        <span id={expiredNoteId} className={styles.note}>
          Workspace expired; use Re-run
        </span>
      )}
      {isTerminal && (
        <button
          className={styles.btn}
          disabled={loading}
          onClick={() => exec(() => api.instances.rerun(instanceId))}
        >
          Re-run
        </button>
      )}
    </div>
  )
}
