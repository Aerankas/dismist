import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { setupServer } from 'msw/node'
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { TooltipProvider } from '@/components/ui/tooltip'
import type { SteeringView } from '@/gen/api.gen'
import { SteeringSection } from './Steering'

vi.mock('@tanstack/react-router', () => ({
  Link: ({ children, className }: { children: React.ReactNode; className?: string }) => (
    <a href="#mock" className={className}>
      {children}
    </a>
  ),
}))

const sampleView: SteeringView = {
  site_id: 'site-1',
  evaluated_at: '2026-12-30T20:00:00Z',
  in_quiet_hours: false,
  interval_sec: 60,
  last_run_at: '2026-12-30T19:59:30Z',
  next_run_at: '2026-12-30T20:00:30Z',
  config: {
    mode: 'manual',
    bands: ['2.4'],
    max_moves_per_run: 2,
    ap_min_uptime_sec: 300,
    client_min_dwell_sec: 300,
    congested_util_pct: 50,
    congested_own_bss_pct: 25,
    sustained_congestion_min: 10,
    min_util_headroom_pct: 15,
    min_rssi_gain_db: 6,
    target_rssi_floor_dbm: -72,
    history_days: 30,
    cooldown_steps_min: [10, 30, 120, 360],
    skip_mobile_clients: true,
    signal_win_rssi_threshold_dbm: -67,
    soft_fence_enabled: true,
    soft_fence_sec: 45,
    quiet_hours: null,
  },
  recommendations: [
    {
      mac: '1c-53-f9-4f-7a-63',
      client_name: 'basement-camera',
      ip: '192.168.3.42',
      band: '2.4',
      category: 'AFFINITY',
      priority: 3,
      source_ap_id: 'ap-1',
      source_ap_name: 'mist-ap33-funhouse',
      target_ap_id: 'ap-2',
      target_ap_name: 'mist-ap33-basement',
      current_rssi: -64,
      target_rssi_est: -48,
      target_rssi_samples: 5,
      rssi_gain_db: 16,
      source_util_pct: 48.1,
      source_own_bss_pct: 16.1,
      target_util_pct: 28,
      mb_per_hr: 145,
      est_airtime_pct: 2.5,
      why: 'preferred AP mist-ap33-basement (prefer) is healthy',
      can_apply: false,
      cannot_apply_reason: 'ap_cmd is not verified or enabled on this AP',
    },
  ],
  suppressed: [],
  sticky_clients: [
    {
      mac: '3c-0b-59-08-84-1a',
      client_name: 'front-door-plug',
      from_ap: 'mist-ap33-basement',
      target_ap: 'mist-ap33-funhouse',
      last_category: 'AFFINITY',
      last_steered_at: '2026-12-30T19:00:00Z',
      attempts: 4,
      cooldown_until: '2026-12-30T21:00:00Z',
      sticky: true,
      last_result: 'returned_to_ap-1',
      current_rssi: -68,
      target_rssi_est: -55,
      rssi_gain_db: 13,
    },
  ],
  affinities: [],
}

const server = setupServer()

beforeAll(() => {
  Element.prototype.scrollIntoView ??= () => {}
  server.listen({})
})
afterEach(() => server.resetHandlers())
afterAll(() => server.close())

function renderSteering(readOnly = false) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <TooltipProvider delayDuration={0}>
      <QueryClientProvider client={qc}>
        <SteeringSection siteId="site-1" readOnly={readOnly} />
      </QueryClientProvider>
    </TooltipProvider>,
  )
}

function defaultAuxHandlers() {
  return [
    http.get('/api/aps', () =>
      HttpResponse.json([
        { id: 'ap-1', name: 'mist-ap33-funhouse', site_id: 'site-1', connected: true, status: 'in_sync' },
        { id: 'ap-2', name: 'mist-ap33-basement', site_id: 'site-1', connected: true, status: 'in_sync' },
      ]),
    ),
    http.get('/api/sites/site-1/clients', () =>
      HttpResponse.json([
        { mac: 'aa-bb-cc-dd-ee-01', name: 'porch-light', ip: '192.168.3.55', ap_id: 'ap-1', ap_name: 'mist-ap33-funhouse' },
      ]),
    ),
  ]
}

describe('SteeringSection', () => {
  it('renders recommendations, disables Apply when can_apply is false, and resets sticky backoff', async () => {
    let resetCalled = false
    let savedMode = ''
    server.use(
      ...defaultAuxHandlers(),
      http.get('/api/sites/site-1/steering', () => HttpResponse.json(sampleView)),
      http.put('/api/sites/site-1/steering', async ({ request }) => {
        const body = (await request.json()) as { mode: string }
        savedMode = body.mode
        return HttpResponse.json({ ...sampleView.config, mode: body.mode })
      }),
      http.delete('/api/sites/site-1/steering/backoff/3c-0b-59-08-84-1a', () => {
        resetCalled = true
        return HttpResponse.json({ mac: '3c-0b-59-08-84-1a', status: 'reset' })
      }),
    )

    const user = userEvent.setup()
    renderSteering()

    expect(await screen.findByText('basement-camera')).toBeInTheDocument()
    const applyBtn = screen.getByRole('button', { name: 'Apply' })
    expect(applyBtn).toBeDisabled()
    expect(applyBtn).toHaveAttribute('title', 'ap_cmd is not verified or enabled on this AP')

    await user.click(screen.getByRole('radio', { name: 'Partial' }))
    await waitFor(() => expect(savedMode).toBe('partial'))

    expect(screen.getByText('front-door-plug')).toBeInTheDocument()
    expect(screen.getByText('3c-0b-59-08-84-1a')).toBeInTheDocument()
    expect(screen.getByText('+13.0 dB')).toBeInTheDocument()
    expect(screen.getByText(/\(-68 → -55 dBm\)/)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Reset' }))
    await waitFor(() => expect(resetCalled).toBe(true))
  })

  it('shows schedule status, empty cooldown state, saves client affinities, and validates settings', async () => {
    let savedMoves = 0
    let savedDwell = 0
    let savedCooldownSteps: number[] = []
    let savedSkipMobile = true
    let savedAffinity: Record<string, unknown> | null = null
    let exemptedMeta: Record<string, unknown> | null = null
    const autoView: SteeringView = {
      ...sampleView,
      config: { ...sampleView.config, mode: 'auto' },
      sticky_clients: [],
      suppressed: [
        {
          mac: 'aa-bb-cc-dd-ee-01',
          client_name: 'porch-light',
          ap_id: 'ap-1',
          ap_name: 'mist-ap33-funhouse',
          band: '2.4',
          reason: 'client_dwell',
          detail: 'connected 45s < 300s',
        },
        {
          mac: 'a4-11-22-33-44-55',
          client_name: 'Pixel-8-Pro',
          ap_id: 'ap-1',
          ap_name: 'mist-ap33-funhouse',
          band: '5',
          reason: 'mobile_client',
          detail: 'same-AP RSSI swing 32 dB across 50 sessions',
        },
      ],
    }
    server.use(
      ...defaultAuxHandlers(),
      http.get('/api/sites/site-1/steering', () => HttpResponse.json(autoView)),
      http.put('/api/sites/site-1/steering', async ({ request }) => {
        const body = (await request.json()) as {
          max_moves_per_run: number
          client_min_dwell_sec: number
          cooldown_steps_min: number[]
          skip_mobile_clients: boolean
        }
        savedMoves = body.max_moves_per_run
        savedDwell = body.client_min_dwell_sec
        savedCooldownSteps = body.cooldown_steps_min
        savedSkipMobile = body.skip_mobile_clients
        return HttpResponse.json({
          ...autoView.config,
          max_moves_per_run: body.max_moves_per_run,
          client_min_dwell_sec: body.client_min_dwell_sec,
          cooldown_steps_min: body.cooldown_steps_min,
          skip_mobile_clients: body.skip_mobile_clients,
          updated_at: '2026-12-30T20:05:00Z',
        })
      }),
      http.put('/api/clients/aa-bb-cc-dd-ee-01/meta', async ({ request }) => {
        savedAffinity = (await request.json()) as Record<string, unknown>
        return HttpResponse.json(savedAffinity)
      }),
      http.put('/api/clients/a4-11-22-33-44-55/meta', async ({ request }) => {
        exemptedMeta = (await request.json()) as Record<string, unknown>
        return HttpResponse.json(exemptedMeta)
      }),
    )

    const user = userEvent.setup()
    renderSteering()

    expect(await screen.findByText(/Runs every 60s/)).toBeInTheDocument()
    expect(screen.getByText('Cooldown & sticky clients (0)')).toBeInTheDocument()

    expect(screen.getByText('Suppressed by guardrails (2)')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: /Suppressed by guardrails/i }))
    expect(screen.getByText('Dwell time')).toBeInTheDocument()
    expect(screen.getByText('porch-light')).toBeInTheDocument()
    expect(screen.getByText('Mobile device')).toBeInTheDocument()
    expect(screen.getByText('Pixel-8-Pro')).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Exempt' }))
    await waitFor(() =>
      expect(exemptedMeta).toMatchObject({
        steering_policy: 'exempt',
        preferred_ap: '',
      }),
    )

    // Set a preferred AP directly from the Client affinities section via searchable combobox.
    await user.click(screen.getByRole('button', { name: /Client affinities/i }))
    await user.click(screen.getByRole('combobox', { name: 'Client' }))
    await user.type(screen.getByPlaceholderText(/Filter by name/i), 'porch')
    await user.click(await screen.findByRole('option', { name: /porch-light/i }))
    await user.selectOptions(screen.getByLabelText('Preferred AP'), 'ap-2')
    await user.click(screen.getByRole('button', { name: 'Save affinity' }))
    await waitFor(() =>
      expect(savedAffinity).toMatchObject({
        preferred_ap: 'ap-2',
        steering_policy: 'prefer',
      }),
    )

    // Settings validation, tooltips, skip mobile toggle, signal win ceiling, soft fence, and dwell field.
    await user.click(screen.getByRole('button', { name: /Settings & quiet hours/i }))
    expect(screen.getByRole('button', { name: 'About Max moves per run' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'About Client min dwell (s)' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'About skip mobile clients' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'About Signal win max RSSI (dBm)' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'About soft-fence sticky clients' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'About Cooldown steps (min)' })).toBeInTheDocument()
    expect(screen.getByLabelText('Signal win max RSSI (dBm)')).toHaveValue(-67)
    expect(screen.getByLabelText('Cooldown steps (min)')).toHaveValue('10, 30, 120, 360')
    expect(screen.getByRole('checkbox', { name: /Soft-fence sticky clients/i })).toBeChecked()
    expect(screen.getByLabelText('Fence duration (s)')).toHaveValue(45)

    const skipMobileBox = screen.getByRole('checkbox', { name: /Skip mobile clients/i })
    expect(skipMobileBox).toBeChecked()
    await user.click(skipMobileBox)
    expect(skipMobileBox).not.toBeChecked()

    const maxMovesInput = screen.getByLabelText('Max moves per run')
    const dwellInput = screen.getByLabelText('Client min dwell (s)')
    const cooldownInput = screen.getByLabelText('Cooldown steps (min)')
    const saveBtn = screen.getByRole('button', { name: 'Save steering settings' })

    await user.clear(maxMovesInput)
    expect(saveBtn).toBeDisabled()
    expect(screen.getByText('Max moves per run must be a whole number between 1 and 20.')).toBeInTheDocument()

    await user.type(maxMovesInput, '4')
    await user.clear(dwellInput)
    await user.type(dwellInput, '120')
    await user.clear(cooldownInput)
    await user.type(cooldownInput, '0, 30')
    expect(saveBtn).toBeDisabled()
    expect(screen.getByText(/Cooldown steps \(min\) must be 1–10 comma-separated/)).toBeInTheDocument()

    await user.clear(cooldownInput)
    await user.type(cooldownInput, '2, 30, 120, 360')
    expect(saveBtn).toBeEnabled()
    await user.click(saveBtn)
    await waitFor(() => {
      expect(savedMoves).toBe(4)
      expect(savedDwell).toBe(120)
      expect(savedCooldownSteps).toEqual([2, 30, 120, 360])
      expect(savedSkipMobile).toBe(false)
    })
    expect(screen.getByLabelText('Max moves per run')).toBeVisible()
  })
})
