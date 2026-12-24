import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'

const instances = vi.hoisted(() => ({
  pause: vi.fn(), resume: vi.fn(), cancel: vi.fn(), retry: vi.fn(), rerun: vi.fn(),
}))
vi.mock('../api/client', () => ({ api: { instances } }))

import InstanceControls from './InstanceControls'

const EXPIRED_AT = '2026-12-24T14:00:00Z'
const EXPIRED_TEXT = 'Workspace expired; use Re-run'
const button = (name: string) => screen.getByRole('button', { name })

describe('InstanceControls: retry and workspace expiry', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    instances.retry.mockResolvedValue({})
    instances.rerun.mockResolvedValue({})
  })

  it('retries a failed run whose workspace is still there', async () => {
    const onAction = vi.fn()
    render(<InstanceControls instanceId="i1" state="failed" onAction={onAction} />)
    expect(button('Retry')).toBeEnabled()
    expect(screen.queryByText(EXPIRED_TEXT)).toBeNull()
    fireEvent.click(button('Retry'))
    await waitFor(() => expect(onAction).toHaveBeenCalled())
    expect(instances.retry).toHaveBeenCalledWith('i1')
  })

  it('disables Retry on an expired run and says why', () => {
    render(<InstanceControls instanceId="i1" state="failed" workspaceExpiredAt={EXPIRED_AT} />)
    expect(button('Retry')).toBeDisabled()
    expect(screen.getByText(EXPIRED_TEXT)).toBeVisible()
    expect(button('Retry')).toHaveAccessibleDescription(EXPIRED_TEXT)
    fireEvent.click(button('Retry'))
    expect(instances.retry).not.toHaveBeenCalled()
  })

  it('keeps Re-run working on an expired run', async () => {
    const onAction = vi.fn()
    render(<InstanceControls instanceId="i1" state="failed" workspaceExpiredAt={EXPIRED_AT} onAction={onAction} />)
    expect(button('Re-run')).toBeEnabled()
    fireEvent.click(button('Re-run'))
    await waitFor(() => expect(onAction).toHaveBeenCalled())
    expect(instances.rerun).toHaveBeenCalledWith('i1')
  })

  it.each(['cancelled', 'completed'] as const)('says nothing on an expired %s run, which has no Retry', (state) => {
    render(<InstanceControls instanceId="i1" state={state} workspaceExpiredAt={EXPIRED_AT} />)
    expect(screen.queryByRole('button', { name: 'Retry' })).toBeNull()
    expect(screen.queryByText(EXPIRED_TEXT)).toBeNull()
    expect(button('Re-run')).toBeEnabled()
  })

  it('refreshes once when the server refuses the retry', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    instances.retry.mockRejectedValue(new Error('API 409: workspace expired; use rerun'))
    const onAction = vi.fn()
    render(<InstanceControls instanceId="i1" state="failed" onAction={onAction} />)
    fireEvent.click(button('Retry'))
    await waitFor(() => expect(button('Retry')).toBeEnabled())
    expect(onAction).toHaveBeenCalledTimes(1)
  })
})
