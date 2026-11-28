import { render, screen, act } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, it, expect, vi } from 'vitest'
import InteractivePanel from './InteractivePanel'
import { useInteractiveSession, type InteractiveSessionState } from '../hooks/useInteractiveSession'
import type { WebSocketEvent } from '../api/types'
import identityFrames from '../api/fixtures/interactive-identity.json'

let receive: (event: WebSocketEvent) => void
const send = vi.fn()
vi.mock('../hooks/useInstanceWebSocket', () => ({
  useInstanceWebSocket: (id: string, onEvent: typeof receive) => {
    expect(id).toBe(identityFrames[0].data.instanceId)
    receive = onEvent
    return { connected: true, send }
  },
}))

// ---------------------------------------------------------------------------
// Helper: build a minimal session object
// ---------------------------------------------------------------------------

function makeSession(overrides: Partial<InteractiveSessionState> = {}): InteractiveSessionState {
  return {
    messages: [],
    streamingContent: '',
    notices: [],
    recovering: false,
    isStreaming: false,
    isActive: true,
    isEnding: false,
    isAbandoning: false,
    sessionKind: 'interactive',
    nodeId: 'review-design',
    error: null,
    connected: true,
    sendMessage: vi.fn(),
    endSession: vi.fn(),
    abandonSession: vi.fn(),
    seedFromInstance: vi.fn(),
    ...overrides,
  }
}

// ---------------------------------------------------------------------------
// Group conflict resolution
// ---------------------------------------------------------------------------

describe('InteractivePanel — group conflict resolution', () => {
  it('does not offer abandon for ordinary sessions', () => {
    render(<InteractivePanel session={makeSession()} nodeName="review-design" />)
    expect(screen.queryByRole('button', { name: /abandon gather/i })).not.toBeInTheDocument()
    expect(screen.getByText('Interactive Session')).toBeInTheDocument()
  })

  it('offers abandon and labels group resolution', async () => {
    const abandonSession = vi.fn()
    const endSession = vi.fn()
    render(<InteractivePanel session={makeSession({ sessionKind: 'group_resolution', abandonSession, endSession })} nodeName="gather-1" />)
    expect(screen.getByText('Gather Conflict Resolution')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /end session/i })).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: /abandon gather/i }))
    expect(abandonSession).toHaveBeenCalledOnce()
    expect(endSession).not.toHaveBeenCalled()
  })

  it('disables abandon while streaming, abandoning, ending or disconnected', () => {
    for (const overrides of [{ isStreaming: true }, { isAbandoning: true }, { isEnding: true }, { connected: false }]) {
      const { unmount } = render(<InteractivePanel session={makeSession({ sessionKind: 'group_resolution', ...overrides })} nodeName="gather-1" />)
      expect(screen.getByRole('button', { name: /abandon gather/i })).toBeDisabled()
      unmount()
    }
  })
})

// ---------------------------------------------------------------------------
// Happy path: panel renders header and node name
// ---------------------------------------------------------------------------

describe('InteractivePanel — committed recovery', () => {
  it('hydrates committed generation and persisted context notice after reconnect without resending user input', () => {
    send.mockClear()
    const owner = identityFrames[0].data.instanceId!
    function ConnectedPanel() {
      return <InteractivePanel session={useInteractiveSession(owner)} nodeName="chat" />
    }
    const history = identityFrames.find((e) => e.type === 'interactive.history' && e.data.invocationId)!
    const notice = history.data.notices![0]
    const restart = identityFrames.find((e) => e.type === 'interactive.turn_restarted')!
    const token = identityFrames.find((e) => e.type === 'interactive.token')!
    const { unmount } = render(<ConnectedPanel />)
    act(() => receive({ ...history, data: { ...history.data, notices: [notice, notice] } }))
    expect(screen.getAllByText(notice.notice)).toHaveLength(1)
    expect(screen.getByText('initial answer')).toBeInTheDocument()
    // History and live delivery of the same durable notice must not duplicate it.
    const noticeFrame = identityFrames.find((e) => e.type === 'interactive.context_notice')!
    act(() => receive({ ...noticeFrame, data: { ...noticeFrame.data, ...notice } }))
    expect(screen.getAllByText(notice.notice)).toHaveLength(1)
    act(() => {
      receive(token)
      receive({ ...restart, data: { ...restart.data, generation: 2 } })
    })
    expect(screen.getByRole('status')).toHaveTextContent(/replaying/i)
    expect(screen.getByText('initial answer')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'End Session' })).toBeDisabled()
    expect(screen.getByRole('textbox')).toBeDisabled()
    unmount()
    render(<ConnectedPanel />)
    act(() => receive({ ...history, data: { ...history.data, generation: 2 } }))
    expect(screen.getByText(notice.notice)).toBeInTheDocument()
    // The hydrated generation fences even the first frame after reconnect.
    act(() => receive({ ...token, data: { ...token.data, token: 'late after reload' } }))
    expect(screen.queryByText('late after reload')).toBeNull()
    expect(screen.queryByRole('status')).toBeNull()
    act(() => receive({ ...history, data: { ...history.data, generation: -1 } }))
    expect(screen.getByText(/Session history unavailable/)).toBeInTheDocument()
    expect(screen.getByText('initial answer')).toBeInTheDocument()
    expect(send).not.toHaveBeenCalled()
  })
})

describe('InteractivePanel — happy path', () => {
  it('renders the node name in the header', () => {
    render(<InteractivePanel session={makeSession()} nodeName="review-design" />)
    expect(screen.getByText('review-design')).toBeInTheDocument()
    expect(screen.getByText('Interactive Session')).toBeInTheDocument()
  })

  it('renders messages from session', () => {
    const session = makeSession({
      messages: [
        { role: 'user', content: 'Hello', key: 0 },
        { role: 'assistant', content: 'Hi there', key: 1 },
      ],
    })
    render(<InteractivePanel session={session} nodeName="review-design" />)
    expect(screen.getByText('Hello')).toBeInTheDocument()
    expect(screen.getByText('Hi there')).toBeInTheDocument()
  })

  it('renders streaming content as a partial message', () => {
    const session = makeSession({ streamingContent: 'I am thinking ab' })
    render(<InteractivePanel session={session} nodeName="review-design" />)
    expect(screen.getByText('I am thinking ab')).toBeInTheDocument()
  })

  it('calls endSession when End Session button is clicked', async () => {
    const endSession = vi.fn()
    const session = makeSession({ endSession })
    render(<InteractivePanel session={session} nodeName="review-design" />)
    await userEvent.click(screen.getByRole('button', { name: /end session/i }))
    expect(endSession).toHaveBeenCalledOnce()
  })
})

// ---------------------------------------------------------------------------
// Typing indicator: shown during early streaming (no tokens yet)
// ---------------------------------------------------------------------------

describe('InteractivePanel — typing indicator', () => {
  it('shows Thinking… indicator when streaming starts with no content yet', () => {
    const session = makeSession({ isStreaming: true, streamingContent: '' })
    render(<InteractivePanel session={session} nodeName="review-design" />)
    expect(screen.getByText(/thinking/i)).toBeInTheDocument()
  })

  it('hides Thinking… indicator when streaming content is present', () => {
    const session = makeSession({ isStreaming: true, streamingContent: 'Some tokens' })
    render(<InteractivePanel session={session} nodeName="review-design" />)
    expect(screen.queryByText(/thinking/i)).not.toBeInTheDocument()
  })

  it('does not show Thinking… indicator when not streaming', () => {
    const session = makeSession({ isStreaming: false })
    render(<InteractivePanel session={session} nodeName="review-design" />)
    expect(screen.queryByText(/thinking/i)).not.toBeInTheDocument()
  })
})

// ---------------------------------------------------------------------------
// Error path: error banner displayed
// ---------------------------------------------------------------------------

describe('InteractivePanel — error banner', () => {
  it('shows error banner when session has an error', () => {
    const session = makeSession({ error: 'LLM call failed' })
    render(<InteractivePanel session={session} nodeName="review-design" />)
    expect(screen.getByText('LLM call failed')).toBeInTheDocument()
  })

  it('does not show error banner when there is no error', () => {
    const session = makeSession({ error: null })
    render(<InteractivePanel session={session} nodeName="review-design" />)
    expect(screen.queryByText(/failed/i)).not.toBeInTheDocument()
  })
})

// ---------------------------------------------------------------------------
// Edge: empty state shown when no messages and not streaming
// ---------------------------------------------------------------------------

describe('InteractivePanel — empty state', () => {
  it('shows waiting message when there are no messages and not streaming', () => {
    const session = makeSession({ messages: [], streamingContent: '', isStreaming: false })
    render(<InteractivePanel session={session} nodeName="review-design" />)
    expect(screen.getByText(/waiting for the assistant/i)).toBeInTheDocument()
  })

  it('hides waiting message once messages are present', () => {
    const session = makeSession({ messages: [{ role: 'user', content: 'hi', key: 0 }] })
    render(<InteractivePanel session={session} nodeName="review-design" />)
    expect(screen.queryByText(/waiting for the assistant/i)).not.toBeInTheDocument()
  })

  it('hides waiting message when streaming (typing indicator replaces it)', () => {
    const session = makeSession({ messages: [], isStreaming: true })
    render(<InteractivePanel session={session} nodeName="review-design" />)
    expect(screen.queryByText(/waiting for the assistant/i)).not.toBeInTheDocument()
  })
})

// ---------------------------------------------------------------------------
// Boundary: End Session button disabled while ending
// ---------------------------------------------------------------------------

describe('InteractivePanel — end session button disabled state', () => {
  it('disables End Session button when isEnding is true', () => {
    const session = makeSession({ isEnding: true })
    render(<InteractivePanel session={session} nodeName="review-design" />)
    expect(screen.getByRole('button', { name: /end session/i })).toBeDisabled()
  })

  it('enables End Session button when isEnding is false', () => {
    const session = makeSession({ isEnding: false })
    render(<InteractivePanel session={session} nodeName="review-design" />)
    expect(screen.getByRole('button', { name: /end session/i })).not.toBeDisabled()
  })

  it('disables End Session button when disconnected', () => {
    // endSession sends over WebSocket; clicking it while disconnected is a
    // silent no-op with no user feedback. Disable it to prevent false clicks.
    const session = makeSession({ connected: false })
    render(<InteractivePanel session={session} nodeName="review-design" />)
    expect(screen.getByRole('button', { name: /end session/i })).toBeDisabled()
  })
})

// ---------------------------------------------------------------------------
// Boundary: input disabled during streaming or disconnected
// ---------------------------------------------------------------------------

describe('InteractivePanel — input disabled state', () => {
  it('disables input and Send button while streaming', () => {
    const session = makeSession({ isStreaming: true, streamingContent: 'tokens' })
    render(<InteractivePanel session={session} nodeName="review-design" />)
    expect(screen.getByRole('textbox')).toBeDisabled()
    expect(screen.getByRole('button', { name: /send/i })).toBeDisabled()
  })

  it('disables input when disconnected', () => {
    const session = makeSession({ connected: false })
    render(<InteractivePanel session={session} nodeName="review-design" />)
    expect(screen.getByRole('textbox')).toBeDisabled()
  })

  it('enables input when connected and not streaming', () => {
    const session = makeSession({ isStreaming: false, connected: true })
    render(<InteractivePanel session={session} nodeName="review-design" />)
    expect(screen.getByRole('textbox')).not.toBeDisabled()
  })
})
