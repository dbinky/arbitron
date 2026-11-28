import { act, cleanup, renderHook } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import fixture from '../api/fixtures/interactive-identity.json'
import { useInteractiveSession } from './useInteractiveSession'

class SessionSocket {
  static sockets: SessionSocket[] = []
  onmessage: ((event: MessageEvent) => void) | null = null
  onopen = null
  onclose = null
  onerror = null
  addEventListener = vi.fn()
  close = vi.fn()
  constructor(readonly url: string) { SessionSocket.sockets.push(this) }
  receive(frame: unknown) { this.onmessage?.({ data: JSON.stringify(frame) } as MessageEvent) }
}

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  SessionSocket.sockets = []
})

it('feeds Go-emitted history and tokens through the real socket decoder to session state', () => {
  vi.stubGlobal('WebSocket', SessionSocket)
  const run = '11111111-1111-4111-8111-111111111111'
  const { result } = renderHook(() => useInteractiveSession(run))
  const socket = SessionSocket.sockets[0]
  expect(socket.url).toContain(`/api/v1/instances/${run}/ws`)
  const history = fixture.find((frame) => frame.type === 'interactive.history')!
  const token = fixture.find((frame) => frame.type === 'interactive.token')!
  act(() => socket.receive(history))
  expect(result.current.messages.map(({ role, content }) => ({ role, content }))).toEqual(history.data.messages)
  expect(result.current.nodeId).toBe('chat')
  act(() => socket.receive({ ...token, data: { ...token.data, generation: 0, token: 'unproven bytes' } }))
  expect(result.current.streamingContent).toBe('')
  expect(result.current.isStreaming).toBe(false)
  act(() => socket.receive(token))
  expect(result.current.streamingContent).toBe('server answer')
  const assistant = fixture.find((frame) => frame.type === 'interactive.message' && frame.data.role === 'assistant')!
  act(() => socket.receive(assistant))
  expect(result.current.streamingContent).toBe('')
  expect(result.current.messages[result.current.messages.length - 1].content).toBe('server answer')
  const error = fixture.find((frame) => frame.type === 'interactive.error')!
  act(() => socket.receive(error))
  expect(result.current.error).toBe('An error occurred processing your request')
})
