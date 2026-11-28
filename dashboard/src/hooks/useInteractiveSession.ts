import { useState, useCallback, useRef, useEffect } from 'react'
import type {
  InteractiveMessage,
  InteractiveContextNoticeEvent,
  InteractiveTurnIdentity,
  WebSocketEvent,
} from '../api/types'
import { decodeInteractiveEvent } from '../api/runnerDecode'
import { useInstanceWebSocket } from './useInstanceWebSocket'

/** A message with a stable key for React list rendering. */
export interface KeyedMessage extends InteractiveMessage {
  /** Stable identifier for use as a React list key. */
  key: number
}

type ContextNotice = InteractiveContextNoticeEvent['data']

function sameNotice(a: ContextNotice, b: ContextNotice): boolean {
  return a.invocationId === b.invocationId && a.requestId === b.requestId
    && a.turnIndex === b.turnIndex && a.generation === b.generation
}

/** Group resolution sessions support explicit abandonment as well as end. */
export type InteractiveSessionKind = 'interactive' | 'group_resolution'

/** State and actions returned by the useInteractiveSession hook. */
export interface InteractiveSessionState {
  /** Complete messages in the conversation. */
  messages: KeyedMessage[]
  /** Partial content being streamed (current assistant response). */
  streamingContent: string
  /** Durable context-loss notices for this session. */
  notices: InteractiveContextNoticeEvent['data'][]
  /** The server is replaying an interrupted turn; never resend user input. */
  recovering: boolean
  /** True while tokens are arriving. */
  isStreaming: boolean
  /** True while the interactive session is live. */
  isActive: boolean
  /** The node ID that initiated the interactive session. */
  nodeId: string | null
  /** Kind of the live session; null when inactive. */
  sessionKind: InteractiveSessionKind | null
  /** Last error message, if any. */
  error: string | null
  /** Whether the WebSocket is connected. */
  connected: boolean
  /** True while the end-session request is in flight (button should be disabled). */
  isEnding: boolean
  /** True while an abandon request is in flight. */
  isAbandoning: boolean
  /** Send a user message to the interactive session. */
  sendMessage: (content: string) => void
  /** End the interactive session. */
  endSession: () => void
  /** Roll back a gather conflict resolution and route failure. */
  abandonSession: () => void
  /**
   * Pre-warm session state from the REST instance response.
   * Activates the panel immediately on page load without waiting for
   * interactive.history — eliminates the flash of the normal side panel.
   * Safe to call multiple times; nodeId and kind are only set if not already known.
   * Callers that know the session is a group resolution pass its kind: no history
   * frame is pushed to a socket that connected before the conflict opened.
   */
  seedFromInstance: (nodeId: string, kind?: InteractiveSessionKind) => void
}

/**
 * Manages an interactive chat session for a workflow instance.
 *
 * Wraps useInstanceWebSocket and provides a chat-specific interface with
 * state management for messages, streaming tokens, and session lifecycle.
 */
export function useInteractiveSession(
  instanceId: string | undefined,
): InteractiveSessionState {
  const [messages, setMessages] = useState<KeyedMessage[]>([])
  const [streamingContent, setStreamingContent] = useState('')
  const [isStreaming, setIsStreaming] = useState(false)
  const [isActive, setIsActive] = useState(false)
  const [isEnding, setIsEnding] = useState(false)
  const [isAbandoning, setIsAbandoning] = useState(false)
  const [sessionKind, setSessionKind] = useState<InteractiveSessionKind | null>(null)
  const [nodeId, setNodeId] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [notices, setNotices] = useState<InteractiveContextNoticeEvent['data'][]>([])
  const [recovering, setRecovering] = useState(false)
  const identityRef = useRef<Omit<InteractiveTurnIdentity, 'instanceId'> | null>(null)
  const generationsRef = useRef(new Map<number, number>())
  const retiredInvocationsRef = useRef(new Set<string>())
  // Counter for stable message keys, persists across re-renders.
  const nextKeyRef = useRef(0)

  useEffect(() => {
    identityRef.current = null
    generationsRef.current.clear()
    retiredInvocationsRef.current.clear()
    setMessages([])
    setNotices([])
    setRecovering(false)
    setStreamingContent('')
    setIsStreaming(false)
    setIsActive(false)
    setIsEnding(false)
    setIsAbandoning(false)
    setSessionKind(null)
    setNodeId(null)
    setError(null)
    nextKeyRef.current = 0
  }, [instanceId])

  // Use a ref to hold the send function so event handler doesn't go stale
  const sendRef = useRef<(data: object) => void>(() => {})

  const assignKey = useCallback((msg: InteractiveMessage): KeyedMessage => {
    return { ...msg, key: nextKeyRef.current++ }
  }, [])

  const handleEvent = useCallback((event: WebSocketEvent) => {
    const e = decodeInteractiveEvent(event)
    const historyError = () => setError('Session history unavailable: invalid or mismatched identity')
    if (!e) {
      if (event.type === 'interactive.history') historyError()
      return
    }
    const data = e.data
    const current = identityRef.current
    const foreignOwner = (event.instanceId && event.instanceId !== instanceId)
      || (event.sourceInstanceId && event.sourceInstanceId !== instanceId)
      || ('instanceId' in data && data.instanceId && data.instanceId !== instanceId)
    if (foreignOwner) {
      if (e.type === 'interactive.history') historyError()
      return
    }
    if (e.type === 'interactive.history') {
      const history = e.data
      if ((current && (!history.invocationId || (history.invocationId === current.invocationId && history.nodeId !== current.nodeId)))
        || (history.invocationId && retiredInvocationsRef.current.has(history.invocationId))
        || history.notices?.some((notice) => notice.instanceId !== instanceId || notice.nodeId !== history.nodeId
          || (history.invocationId && notice.invocationId !== history.invocationId))) {
        historyError()
        return
      }
    } else if (current && (!data.invocationId || data.invocationId !== current.invocationId || data.nodeId !== current.nodeId)) {
      return
    }
    // A move notice has its own request identity; it must not rebind the
    // accepted user request or advance the streaming cursor.
    if (e.type === 'interactive.context_notice') {
      if (e.data.generation < (generationsRef.current.get(e.data.turnIndex) ?? 0)) return
    } else if (data.invocationId && data.nodeId && data.requestId && data.turnIndex !== undefined && data.generation !== undefined) {
      const next = { invocationId: data.invocationId, nodeId: data.nodeId, requestId: data.requestId,
        turnIndex: data.turnIndex, generation: data.generation }
      if (!current || current.invocationId !== next.invocationId) {
        if (current) retiredInvocationsRef.current.add(current.invocationId)
        generationsRef.current.clear()
        setMessages([])
        setNotices([])
        setStreamingContent('')
        setIsStreaming(false)
        setRecovering(false)
      } else {
        const highest = generationsRef.current.get(next.turnIndex) ?? 0
        if (next.generation < highest || next.turnIndex < current.turnIndex
          || (e.type !== 'interactive.history' && next.turnIndex === current.turnIndex && next.requestId !== current.requestId)) return
        if (next.turnIndex > current.turnIndex) {
          setStreamingContent('')
          setIsStreaming(false)
          setRecovering(false)
        }
      }
      generationsRef.current.set(next.turnIndex, next.generation)
      identityRef.current = next
    }
    switch (e.type) {
      case 'interactive.history':
        nextKeyRef.current = 0
        setMessages(e.data.messages.map((m) => ({ ...m, key: nextKeyRef.current++ })))
        setNodeId(e.data.nodeId)
        setSessionKind(e.data.sessionKind === 'group_resolution' ? 'group_resolution' : 'interactive')
        setIsActive(true)
        setError(null)
        setStreamingContent('')
        setIsStreaming(false)
        setRecovering(false)
        setNotices((e.data.notices ?? []).filter((notice, index, all) =>
          all.findIndex((other) => sameNotice(notice, other)) === index))
        break

      case 'interactive.turn_restarted':
        setStreamingContent('')
        setIsStreaming(false)
        setRecovering(true)
        break

      case 'interactive.context_notice':
        setNotices((previous) => previous.some((notice) => sameNotice(notice, e.data)) ? previous : [...previous, e.data])
        break

      case 'interactive.message':
        if (e.data.role === 'assistant') {
          // Replace streaming content with the complete message
          setStreamingContent('')
          setIsStreaming(false)
          setRecovering(false)
        }
        setMessages((prev) => [
          ...prev,
          assignKey({ role: e.data.role, content: e.data.content }),
        ])
        break

      case 'interactive.token':
        setStreamingContent((prev) => prev + e.data.token)
        setIsStreaming(true)
        break

      case 'interactive.ended':
        // A still-conflicted end opens a fresh attempt at the same node with no
        // history frame; the ended attempt's transcript must not carry over.
        if (e.data?.sessionKind === 'group_resolution') setMessages([])
        setIsActive(false)
        setRecovering(false)
        setIsEnding(false)
        setIsAbandoning(false)
        setSessionKind(null)
        setNodeId(null)
        setStreamingContent('')
        setIsStreaming(false)
        break

      case 'interactive.error':
        setError(e.data.message)
        setRecovering(false)
        setIsStreaming(false)
        setStreamingContent('')
        setIsEnding(false)
        setIsAbandoning(false)
        break

      default:
        // Ignore non-interactive events (instance state changes, etc.)
        break
    }
  }, [assignKey, instanceId])

  const { connected, send } = useInstanceWebSocket(instanceId, handleEvent)
  sendRef.current = send

  const sendMessage = useCallback(
    (content: string) => {
      sendRef.current({ type: 'interactive.send', content })
    },
    [],
  )

  const endSession = useCallback(() => {
    setIsEnding(true)
    sendRef.current({ type: 'interactive.end' })
  }, [])

  const abandonSession = useCallback(() => {
    setIsAbandoning(true)
    sendRef.current({ type: 'interactive.abandon' })
  }, [])

  const seedFromInstance = useCallback((newNodeId: string, kind: InteractiveSessionKind = 'interactive') => {
    setIsActive(true)
    setNodeId((current) => current ?? newNodeId)
    setSessionKind((current) => current ?? kind)
  }, [])

  return {
    messages,
    streamingContent,
    notices,
    recovering,
    isStreaming,
    isActive,
    isEnding,
    isAbandoning,
    sessionKind,
    nodeId,
    error,
    connected,
    sendMessage,
    endSession,
    abandonSession,
    seedFromInstance,
  }
}
