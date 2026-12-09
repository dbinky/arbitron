import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { it, expect, vi, beforeEach } from 'vitest'
import Settings from './Settings'
import { api } from '../api/client'

vi.mock('../hooks/useSystemWebSocket', () => ({
  useSystemWebSocket: () => ({ connected: true }),
}))

vi.mock('../api/client', () => ({
  api: {
    system: {
      getConfig: vi.fn(),
      getSettings: vi.fn(),
      updateSettings: vi.fn(),
      updateQueueConfig: vi.fn(),
      updateTeamsConfig: vi.fn(),
    },
  },
}))

const baseConfig = {
  server: { host: 'localhost', port: 8080, publicBaseUrl: 'http://localhost:8080' },
  database: { connected: true },
  workspace: { path: './ws' },
  llm: { provider: 'anthropic', apiKey: '**REDACTED**' },
  logging: { level: 'info', file: 'a.log' },
  tracing: { enabled: false, exportDir: './t' },
  queue: { globalCap: 20, perUserCap: 5, runningCount: 0, queuedCount: 0, waitingCount: 0 },
  teams: { enabled: false, webhookUrl: '' },
}

beforeEach(() => {
  vi.clearAllMocks()
  vi.mocked(api.system.getSettings).mockResolvedValue({ catalogUrl: 'https://models.dev/api.json', teamsWebhookUrl: '', teamsConfigured: false })
})

// Happy-path: configured + enabled state renders from the redacted config.
it('renders Configured and a checked toggle when teams is set + enabled', async () => {
  vi.mocked(api.system.getConfig).mockResolvedValue({
    ...baseConfig,
    teams: { enabled: true, webhookUrl: '**REDACTED**' },
  } as never)

  render(<Settings />)

  expect(await screen.findByText('Configured')).toBeInTheDocument()
  expect(screen.getByRole('checkbox')).toBeChecked()
  // The redacted sentinel must never be placed into the input value.
  expect(within(screen.getByText('Teams Notifications').parentElement!).getByRole('textbox')).toHaveValue('')
})

// Edge-case: empty webhook reads back as "Not configured".
it('renders Not configured when webhook is empty', async () => {
  vi.mocked(api.system.getConfig).mockResolvedValue(baseConfig as never)
  render(<Settings />)
  expect(await within((await screen.findByText('Teams Notifications')).parentElement!).findByText('Not configured')).toBeInTheDocument()
})

// Success: entering a URL + toggling + Save calls updateTeamsConfig and shows success.
it('saves webhookUrl + enabled and shows the success message', async () => {
  vi.mocked(api.system.getConfig).mockResolvedValue(baseConfig as never)
  vi.mocked(api.system.updateTeamsConfig).mockResolvedValue({
    enabled: true,
    webhookUrl: '**REDACTED**',
  } as never)

  render(<Settings />)
  await screen.findByText('Teams Notifications')

  await userEvent.type(within(screen.getByText('Teams Notifications').parentElement!).getByRole('textbox'), 'https://new.example.com/hook')
  await userEvent.click(screen.getByRole('checkbox'))
  await userEvent.click(screen.getAllByRole('button', { name: /save/i })[1])

  await waitFor(() =>
    expect(api.system.updateTeamsConfig).toHaveBeenCalledWith({
      enabled: true,
      webhookUrl: 'https://new.example.com/hook',
    }),
  )
  expect(await screen.findByText('Saved successfully.')).toBeInTheDocument()
})

// Failure: a rejected save surfaces an error and the form stays usable.
it('surfaces a save error without crashing', async () => {
  vi.mocked(api.system.getConfig).mockResolvedValue(baseConfig as never)
  vi.mocked(api.system.updateTeamsConfig).mockRejectedValue(new Error('API 400: bad url'))

  render(<Settings />)
  await screen.findByText('Teams Notifications')

  await userEvent.type(within(screen.getByText('Teams Notifications').parentElement!).getByRole('textbox'), 'bad')
  await userEvent.click(screen.getAllByRole('button', { name: /save/i })[1])

  expect(await screen.findByText(/API 400/)).toBeInTheDocument()
  expect(within(screen.getByText('Teams Notifications').parentElement!).getByRole('textbox')).toBeInTheDocument() // still rendered
})

// Edge-case: a blank-URL Save omits webhookUrl so the stored secret is kept.
it('omits webhookUrl on Save when the input is blank', async () => {
  vi.mocked(api.system.getConfig).mockResolvedValue({
    ...baseConfig,
    teams: { enabled: true, webhookUrl: '**REDACTED**' },
  } as never)
  vi.mocked(api.system.updateTeamsConfig).mockResolvedValue({
    enabled: false,
    webhookUrl: '**REDACTED**',
  } as never)

  render(<Settings />)
  await screen.findByText('Teams Notifications')

  await userEvent.click(screen.getByRole('checkbox')) // toggle enabled -> false
  await userEvent.click(screen.getAllByRole('button', { name: /save/i })[1])

  await waitFor(() =>
    expect(api.system.updateTeamsConfig).toHaveBeenCalledWith({ enabled: false }),
  )
})

// Error: a failed initial load renders the existing top-level error path.
it('renders the error path when initial config load fails', async () => {
  vi.mocked(api.system.getConfig).mockRejectedValue(new Error('boom'))
  render(<Settings />)
  expect(await screen.findByText('boom')).toBeInTheDocument()
})

it('SettingsModelAnnouncements edits, preserves and clears the separate model webhook', async () => {
  vi.mocked(api.system.getConfig).mockResolvedValue(baseConfig as never)
  vi.mocked(api.system.getSettings).mockResolvedValue({ catalogUrl: 'https://models.dev/api.json', teamsWebhookUrl: '**REDACTED**', teamsConfigured: true })
  vi.mocked(api.system.updateSettings).mockImplementation(async (patch) => ({ catalogUrl: patch.catalogUrl ?? 'https://models.dev/api.json', teamsWebhookUrl: patch.teamsWebhookUrl === '' ? '' : '**REDACTED**', teamsConfigured: patch.teamsWebhookUrl !== '' }))
  render(<Settings />)
  const card = within((await screen.findByText('Model Announcements')).parentElement!)
  expect(await card.findByText('Configured')).toBeInTheDocument()
  const catalog = card.getByLabelText('Catalog URL')
  const webhook = card.getByLabelText('Replacement webhook URL')
  await waitFor(() => expect(catalog).toHaveValue('https://models.dev/api.json'))
  expect(webhook).toHaveValue('')
  await userEvent.clear(catalog)
  await userEvent.type(catalog, 'https://catalog.test/custom.json')
  await userEvent.click(card.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(api.system.updateSettings).toHaveBeenLastCalledWith({ catalogUrl: 'https://catalog.test/custom.json' }))
  await userEvent.type(webhook, 'https://teams.example.test/hooks/replacement')
  await userEvent.click(card.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(api.system.updateSettings).toHaveBeenLastCalledWith({ teamsWebhookUrl: 'https://teams.example.test/hooks/replacement' }))
  await waitFor(() => expect(webhook).toHaveValue(''))
  await userEvent.click(card.getByRole('button', { name: 'Refresh' }))
  await waitFor(() => expect(api.system.getSettings).toHaveBeenCalledTimes(2))
  expect(webhook).toHaveValue('')
  await userEvent.click(card.getByRole('button', { name: 'Clear webhook' }))
  await waitFor(() => expect(api.system.updateSettings).toHaveBeenLastCalledWith({ teamsWebhookUrl: '' }))
  expect(await card.findByText('Not configured')).toBeInTheDocument()
  expect(api.system.updateTeamsConfig).not.toHaveBeenCalled()
})

it('SettingsModelAnnouncements saves only the webhook when the loaded catalog URL is redacted', async () => {
  const catalogUrl = 'https://catalog.test/m.json?token=REDACTED'
  vi.mocked(api.system.getConfig).mockResolvedValue(baseConfig as never)
  vi.mocked(api.system.getSettings).mockResolvedValue({ catalogUrl, teamsWebhookUrl: '', teamsConfigured: false })
  vi.mocked(api.system.updateSettings).mockResolvedValue({ catalogUrl, teamsWebhookUrl: '**REDACTED**', teamsConfigured: true })
  render(<Settings />)
  const card = within((await screen.findByText('Model Announcements')).parentElement!)
  await waitFor(() => expect(card.getByLabelText('Catalog URL')).toHaveValue(catalogUrl))
  await userEvent.type(card.getByLabelText('Replacement webhook URL'), 'https://teams.example.test/hooks/replacement')
  await userEvent.click(card.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(api.system.updateSettings).toHaveBeenCalledExactlyOnceWith({ teamsWebhookUrl: 'https://teams.example.test/hooks/replacement' }))
  expect(await card.findByText('Configured')).toBeInTheDocument()
  expect(card.getByLabelText('Catalog URL')).toHaveValue(catalogUrl)
  expect(card.getByLabelText('Replacement webhook URL')).toHaveValue('')
})

it('SettingsModelAnnouncements surfaces load and save faults without echoing secrets', async () => {
  vi.mocked(api.system.getConfig).mockResolvedValue(baseConfig as never)
  vi.mocked(api.system.getSettings).mockRejectedValue(new Error('settings unavailable'))
  vi.mocked(api.system.updateSettings).mockRejectedValue(new Error('storage unavailable'))
  render(<Settings />)
  const card = within((await screen.findByText('Model Announcements')).parentElement!)
  expect(await card.findByText('settings unavailable')).toBeInTheDocument()
  vi.mocked(api.system.getSettings).mockResolvedValue({ catalogUrl: 'https://models.dev/api.json', teamsWebhookUrl: '**REDACTED**', teamsConfigured: true })
  await userEvent.click(card.getByRole('button', { name: 'Refresh' }))
  await card.findByText('Configured')
  await userEvent.type(card.getByLabelText('Replacement webhook URL'), 'https://teams.example.test/hooks/test-secret')
  await userEvent.click(card.getByRole('button', { name: 'Save' }))
  expect(await card.findByText('storage unavailable')).toBeInTheDocument()
  expect(card.queryByText(/test-secret/)).not.toBeInTheDocument()
})

// G-26 (owner decision 2026-12-09): queue caps accept exactly 1..256.
it('bounds the queue cap inputs to 1..256', async () => {
  vi.mocked(api.system.getConfig).mockResolvedValue(baseConfig as never)
  render(<Settings />)

  const global = await screen.findByLabelText('Global Cap')
  const perUser = screen.getByLabelText('Per-User Cap')
  for (const input of [global, perUser]) {
    expect(input).toHaveAttribute('min', '1')
    expect(input).toHaveAttribute('max', '256')
    expect(input).toHaveAttribute('step', '1')
  }
  expect(global).toHaveValue(20)
  expect(perUser).toHaveValue(5)
})

it('saves in-range queue caps, including the 256 bound', async () => {
  vi.mocked(api.system.getConfig).mockResolvedValue(baseConfig as never)
  vi.mocked(api.system.updateQueueConfig).mockResolvedValue({ globalCap: 256, perUserCap: 1 } as never)
  render(<Settings />)

  const global = await screen.findByLabelText('Global Cap')
  await userEvent.clear(global)
  await userEvent.type(global, '256')
  const perUser = screen.getByLabelText('Per-User Cap')
  await userEvent.clear(perUser)
  await userEvent.type(perUser, '1')
  await userEvent.click(screen.getAllByRole('button', { name: /save/i })[0])

  await waitFor(() => expect(api.system.updateQueueConfig).toHaveBeenCalledWith(256, 1))
})

it.each(['0', '257'])('refuses to save an out-of-range queue cap (%s)', async (value) => {
  vi.mocked(api.system.getConfig).mockResolvedValue(baseConfig as never)
  render(<Settings />)

  const global = await screen.findByLabelText('Global Cap')
  await userEvent.clear(global)
  await userEvent.type(global, value)

  const save = screen.getAllByRole('button', { name: /save/i })[0]
  expect(save).toBeDisabled()
  expect(screen.getByText('Caps must be whole numbers from 1 to 256.')).toBeInTheDocument()
  await userEvent.click(save)
  expect(api.system.updateQueueConfig).not.toHaveBeenCalled()
})

// A stored 0 (config.yaml "unlimited") still loads and is shown as it is, but
// cannot be written back until it is in range.
it('shows a stored unlimited (0) cap and blocks saving it', async () => {
  vi.mocked(api.system.getConfig).mockResolvedValue({
    ...baseConfig,
    queue: { ...baseConfig.queue, globalCap: 0 },
  } as never)
  render(<Settings />)

  expect(await screen.findByLabelText('Global Cap')).toHaveValue(0)
  expect(screen.getAllByRole('button', { name: /save/i })[0]).toBeDisabled()
})
