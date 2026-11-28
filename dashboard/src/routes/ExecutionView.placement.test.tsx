import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter, Route, Routes } from 'react-router-dom'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { GraphState, Instance, NodeExecution } from '../api/types'
import type { WorkflowDefinition } from '../graph/types'
import type { RunnerMark } from '../graph/runnerMarks'
import RunnerStripe from '../graph/nodes/RunnerStripe'

vi.mock('@xyflow/react', async () => ({
  ...(await vi.importActual<typeof import('@xyflow/react')>('@xyflow/react')),
  ReactFlow: (props: {
    nodes: Array<{ id: string; data: Record<string, unknown> }>
    edges: Array<{ id: string; source: string; target: string; label?: unknown }>
    onNodeClick?: (e: unknown, n: unknown) => void
    children?: React.ReactNode
  }) => (
    <div>
      {props.nodes.map((node) => {
        return <div key={node.id} data-testid={`node-${node.id}`} onClick={() => props.onNodeClick?.({}, node)}>
          <RunnerStripe mark={node.data.runnerMark as RunnerMark | undefined} />
        </div>
      })}
      {props.edges.map((edge) => (
        <div key={edge.id} data-testid={`edge-${edge.source}-${edge.target}`}>
          {typeof edge.label === 'string' ? edge.label : ''}
        </div>
      ))}
      {props.children}
    </div>
  ),
  ReactFlowProvider: ({ children }: { children: React.ReactNode }) => children,
  Background: () => null,
  Controls: () => null,
  MarkerType: { ArrowClosed: 'arrowclosed' },
  useNodes: () => [],
  useStoreApi: () => ({ getState: () => ({ domNode: document.body }) }),
  useReactFlow: () => ({ flowToScreenPosition: (p: unknown) => p, setCenter: vi.fn(), getZoom: () => 1, fitBounds: vi.fn(() => Promise.resolve(true)), fitView: vi.fn() }),
}))

const node = (id: string, type: string) => ({ id, type, label: id.toUpperCase(), description: '', config: {} })
const definition: WorkflowDefinition = {
  name: 'review-flow', description: '', author: '',
  nodes: [node('plan', 'llm_call'), node('gate', 'conditional'), node('review', 'agent_call'), node('later', 'script')],
  edges: [{ source: 'plan', target: 'gate' }, { source: 'gate', target: 'review', label: 'yes' }, { source: 'review', target: 'later' }],
}
const NOTICE = 'interrupted work may repeat external effects; exactly-once effects are not guaranteed'
const run = {
  id: 'run-1', ownerId: 'u1', workflowName: 'review-flow', state: 'running', priority: 'normal', variables: {}, originalVariables: {},
  currentNodeId: 'review', createdAt: '2026-11-20T09:00:00Z', updatedAt: '2026-11-20T10:00:00Z', workflowSnapshot: definition,
  interactiveActive: false, interactiveNodeId: null,
  workspaceMoves: [{ from: 'builtin', to: 'mac-a', reason: 'builtin subscription exhausted', bytes: 4096, generation: 2,
    at: '2026-11-20T09:30:00Z', targetJobId: 'review-job', nodeId: 'review' }],
} as unknown as Instance
const execution = (nodeId: string, over: Partial<NodeExecution> = {}): NodeExecution => ({
  id: nodeId, instanceId: run.id, nodeId, attempt: 1, status: 'succeeded', startedAt: '2026-11-20T09:10:00Z', ...over,
})
const review = execution('review', {
  attempt: 2, startedAt: '2026-11-20T09:31:00Z', runnerId: 'mac-a', sourceId: 'mac-a/anthropic_subscription/-', placementReason: 'workspace home',
  recovery: [{ nodeId: 'review', jobId: 'review-job', runnerId: 'builtin', reason: 'runner_lost', at: '2026-11-20T09:25:00Z', text: NOTICE }],
  placementHistory: [
    { jobId: 'review-job', runnerId: 'builtin', sourceId: 'builtin/anthropic_subscription/-', reason: 'only eligible runner', outcome: 'exhausted', generation: 1, at: '2026-11-20T09:20:00Z' },
    { jobId: 'review-job', runnerId: 'mac-a', sourceId: 'mac-a/anthropic_subscription/-', reason: 'workspace home', outcome: '', generation: 2, at: '2026-11-20T09:31:00Z' },
  ],
})
const aggregate: GraphState = {
  rootInstanceId: run.id, version: 'v1', active: true, warnings: [], groups: [],
  contexts: [{ instanceId: run.id, kind: 'root', state: 'running', blocking: true, redacted: false,
    nodes: [{ instanceId: run.id, nodeId: 'plan', state: 'completed' }, { instanceId: run.id, nodeId: 'review', state: 'running' }] }],
}
const notFound = () => Promise.reject(new Error('API 404: not found'))
const apiMock = vi.hoisted(() => ({
  me: vi.fn(() => Promise.reject(new Error('API 401: unauthenticated'))),
  instances: {
    get: vi.fn(), getTrace: vi.fn(), getVariables: vi.fn(), getNodeTrace: vi.fn(), graphState: vi.fn(),
    getLayout: vi.fn(),
    retryLayout: vi.fn(), pause: vi.fn(), resume: vi.fn(), cancel: vi.fn(), retry: vi.fn(), rerun: vi.fn(),
  },
}))
vi.mock('../api/client', () => ({ api: apiMock }))

class StubSocket {
  static readonly OPEN = 1
  readyState = 0
  onopen: (() => void) | null = null
  onmessage: ((m: { data: string }) => void) | null = null
  onclose: (() => void) | null = null
  onerror: (() => void) | null = null
  constructor(readonly url: string) {}
  addEventListener() {}
  send() {}
  close() {}
}

import ExecutionView from './ExecutionView'

beforeEach(() => {
  vi.stubGlobal('WebSocket', StubSocket)
  apiMock.instances.get.mockImplementation((id: string) => id === run.id ? Promise.resolve(run) : notFound())
  apiMock.instances.getTrace.mockImplementation((id: string) => id === run.id ? Promise.resolve([execution('plan', { runnerId: 'builtin' }), review]) : notFound())
  apiMock.instances.getVariables.mockImplementation((id: string) => id === run.id ? Promise.resolve({}) : notFound())
  apiMock.instances.getLayout.mockImplementation((id: string) => id === run.id ? Promise.resolve({ savedRevision: '', displayStatus: 'pending', available: false }) : notFound())
  apiMock.instances.getNodeTrace.mockImplementation((id: string, nodeId: string) => id === run.id && nodeId === 'review' ? Promise.resolve(review) : notFound())
  apiMock.instances.graphState.mockImplementation((id: string) => id === run.id ? Promise.resolve(aggregate) : notFound())
})
afterEach(() => {
  vi.unstubAllGlobals()
  vi.clearAllMocks()
})

function renderView() {
  return render(
    <MemoryRouter initialEntries={['/instances/run-1']}>
      <Routes><Route path="/instances/:id" element={<ExecutionView />} /></Routes>
    </MemoryRouter>,
  )
}

describe('ExecutionView — runner placement', () => {
  it('colours nodes by runner (server-side grey) and badges the exact target-job edge where the workspace moved', async () => {
    renderView()
    expect(await screen.findByRole('img', { name: 'Ran on mac-a' })).toHaveAttribute('data-runner', 'mac-a')
    expect(within(screen.getByTestId('node-plan')).getByRole('img', { name: 'Ran on builtin' })).toHaveAttribute('data-runner', 'builtin')
    expect(within(screen.getByTestId('node-gate')).getByRole('img', { name: 'Runs on the server' })).toHaveAttribute('data-runner', 'server')
    expect(within(screen.getByTestId('node-later')).queryByRole('img')).not.toBeInTheDocument()
    expect(screen.getByTestId('edge-gate-review')).toHaveTextContent('yes · workspace moved builtin → mac-a')
    expect(screen.getByTestId('edge-plan-gate')).not.toHaveTextContent('workspace moved')
    expect(screen.getByTestId('edge-review-later')).not.toHaveTextContent('workspace moved')
  })

  it('keeps drain-only and unmatched-job moves in home history without inventing execution edges', async () => {
    const movedRun = { ...run, workspaceMoves: [
      { ...run.workspaceMoves![0], targetJobId: undefined },
      { ...run.workspaceMoves![0], targetJobId: 'another-job', generation: 3 },
    ] }
    apiMock.instances.get.mockImplementation((id: string) => id === run.id ? Promise.resolve(movedRun) : notFound())
    renderView()
    await screen.findByRole('img', { name: 'Ran on mac-a' })
    expect(screen.getByTestId('edge-gate-review')).toHaveTextContent(/^yes$/)
    fireEvent.click(screen.getByTestId('node-review'))
    await screen.findByRole('link', { name: 'mac-a' })
    expect(screen.getByTestId('placement-panel')).toHaveTextContent('builtin → mac-a · builtin subscription exhausted')
  })

  it('the node panel shows placement reason, source, attempts, home history and the durable recovery notice', async () => {
    renderView()
    fireEvent.click(await screen.findByTestId('node-review'))
    expect(await screen.findByRole('link', { name: 'mac-a' })).toHaveAttribute('href', '/pool/runners/mac-a')
    const panel = screen.getByTestId('placement-panel')
    expect(panel).toHaveTextContent('workspace home')
    expect(panel).toHaveTextContent('mac-a/anthropic_subscription/-')
    expect(panel).toHaveTextContent('builtin · builtin/anthropic_subscription/- · only eligible runner · subscription exhausted')
    expect(panel).toHaveTextContent('builtin → mac-a · builtin subscription exhausted')
    expect(panel).toHaveTextContent(NOTICE)
    expect(apiMock.instances.getNodeTrace).toHaveBeenCalledWith(run.id, 'review')
  })

  it('a server-side node says it runs on the server', async () => {
    renderView()
    fireEvent.click(await screen.findByTestId('node-gate'))
    await waitFor(() => expect(screen.getByTestId('placement-panel')).toHaveTextContent('Runs on the server'))
  })
})
