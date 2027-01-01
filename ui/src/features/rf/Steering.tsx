import { useState } from 'react'
import { Link } from '@tanstack/react-router'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import { ArrowRight, Check, ChevronsUpDown, Info, Loader2, Play, RotateCcw, Shuffle, X } from 'lucide-react'
import { api } from '@/api/client'
import { describeError } from '@/api/errors'
import { keys } from '@/api/keys'
import { siteAPsQuery } from '@/api/queries/aps'
import { siteClientsQuery } from '@/api/queries/clients'
import {
  applySteering,
  putSteering,
  resetAllSteeringBackoffs,
  resetSteeringBackoff,
  steeringQuery,
  type SteeringAffinityView,
  type SteeringBackoffView,
  type SteeringConfigInput,
  type SteeringConfigView,
  type SteeringRecommendationView,
  type SteeringSuppressedView,
} from '@/api/queries/steering'
import { Chip } from '@/components/app/StatusChip'
import { RelativeTime } from '@/components/app/RelativeTime'
import { ErrorState, SkeletonRows } from '@/components/app/states'
import { Button } from '@/components/ui/button'
import { Command, CommandEmpty, CommandInput, CommandItem, CommandList } from '@/components/ui/command'
import { Input, inputClass } from '@/components/ui/input'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'
import { cn } from '@/lib/utils'
import { Segmented } from '@/features/settings/kit/primitives'
import { Section } from '@/features/settings/kit/Section'

type SteeringMode = 'manual' | 'partial' | 'auto'

const CATEGORY_LABEL: Record<string, string> = {
  AFFINITY: 'Affinity',
  SIGNAL_WIN: 'Signal win',
  AIRTIME_BALANCE: 'Airtime balance',
}

const SUPPRESSED_LABEL: Record<string, string> = {
  mobile_client: 'Mobile device',
  client_dwell: 'Dwell time',
  cooldown: 'Cooldown',
  sticky_backoff: 'Sticky',
  steering_pending: 'Steering pending',
  exempt: 'Exempt',
  preferred_ap_unavailable: 'Preferred AP offline',
  insufficient_history: 'No RSSI history',
  current_ap_stronger: 'Current AP stronger',
  preferred_ap_weaker: 'Preferred AP weaker',
  missing_rssi: 'Missing RSSI',
  unknown_ap_radio: 'Missing telemetry',
}

const POLICY_LABEL: Record<string, string> = {
  prefer: 'Prefer AP',
  prefer_if_stronger: 'Prefer if stronger',
  exempt: 'Exempt',
  auto: 'Auto',
}

function categoryTone(category: string): 'good' | 'info' | 'warn' {
  if (category === 'AFFINITY') return 'info'
  if (category === 'SIGNAL_WIN') return 'good'
  return 'warn'
}

function InfoTip({ label, text }: { label: string; text: string }) {
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <button
          type="button"
          aria-label={label}
          className="inline-flex size-4 shrink-0 items-center justify-center rounded-full text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          <Info className="size-3.5" aria-hidden="true" />
        </button>
      </TooltipTrigger>
      <TooltipContent className="max-w-64 text-wrap leading-relaxed">{text}</TooltipContent>
    </Tooltip>
  )
}

function FieldLabel({ htmlFor, label, tip }: { htmlFor: string; label: string; tip: string }) {
  return (
    <div className="flex items-center gap-1.5">
      <label htmlFor={htmlFor} className="text-muted-foreground">
        {label}
      </label>
      <InfoTip label={`About ${label}`} text={tip} />
    </div>
  )
}

function toConfigInput(cfg: SteeringConfigView, patch: Partial<SteeringConfigInput> = {}): SteeringConfigInput {
  return {
    mode: cfg.mode,
    bands: [...cfg.bands],
    max_moves_per_run: cfg.max_moves_per_run,
    ap_min_uptime_sec: cfg.ap_min_uptime_sec,
    client_min_dwell_sec: cfg.client_min_dwell_sec,
    congested_util_pct: cfg.congested_util_pct,
    congested_own_bss_pct: cfg.congested_own_bss_pct,
    sustained_congestion_min: cfg.sustained_congestion_min,
    min_util_headroom_pct: cfg.min_util_headroom_pct,
    min_rssi_gain_db: cfg.min_rssi_gain_db,
    target_rssi_floor_dbm: cfg.target_rssi_floor_dbm,
    history_days: cfg.history_days,
    cooldown_steps_min: [...cfg.cooldown_steps_min],
    skip_mobile_clients: cfg.skip_mobile_clients,
    signal_win_rssi_threshold_dbm: cfg.signal_win_rssi_threshold_dbm,
    soft_fence_enabled: cfg.soft_fence_enabled,
    soft_fence_sec: cfg.soft_fence_sec,
    quiet_hours: cfg.quiet_hours ? { ...cfg.quiet_hours } : undefined,
    ...patch,
  }
}

const HHMM_RE = /^([01]\d|2[0-3]):[0-5]\d$/

interface SettingsDraft {
  bands: string[]
  maxMoves: string
  clientDwell: string
  congestedUtil: string
  sustainedMin: string
  minGain: string
  signalWinMaxRssi: string
  rssiFloor: string
  cooldownSteps: string
  skipMobile: boolean
  softFenceEnabled: boolean
  softFenceSec: string
  qhEnabled: boolean
  qhStart: string
  qhEnd: string
}

function draftFromCfg(cfg: SteeringConfigView): SettingsDraft {
  return {
    bands: [...cfg.bands],
    maxMoves: String(cfg.max_moves_per_run),
    clientDwell: String(cfg.client_min_dwell_sec),
    congestedUtil: String(cfg.congested_util_pct),
    sustainedMin: String(cfg.sustained_congestion_min),
    minGain: String(cfg.min_rssi_gain_db),
    signalWinMaxRssi: String(cfg.signal_win_rssi_threshold_dbm),
    rssiFloor: String(cfg.target_rssi_floor_dbm),
    cooldownSteps: cfg.cooldown_steps_min.join(', '),
    skipMobile: cfg.skip_mobile_clients,
    softFenceEnabled: cfg.soft_fence_enabled,
    softFenceSec: String(cfg.soft_fence_sec),
    qhEnabled: Boolean(cfg.quiet_hours?.enabled),
    qhStart: cfg.quiet_hours?.start ?? '22:00',
    qhEnd: cfg.quiet_hours?.end ?? '07:00',
  }
}

function parseBoundedNumber(raw: string, min: number, max: number, integerOnly = false): number | null {
  const trimmed = raw.trim()
  if (trimmed === '') return null
  const num = Number(trimmed)
  if (!Number.isFinite(num) || num < min || num > max) return null
  if (integerOnly && !Number.isInteger(num)) return null
  return num
}

function parseCooldownSteps(raw: string): number[] | null {
  const parts = raw
    .split(',')
    .map((p) => p.trim())
    .filter((p) => p !== '')
  if (parts.length < 1 || parts.length > 10) return null
  const out: number[] = []
  for (const part of parts) {
    if (!/^\d+$/.test(part)) return null
    const num = Number(part)
    if (!Number.isInteger(num) || num < 1 || num > 10080) return null
    out.push(num)
  }
  return out
}

function formatStepDuration(minutes: number): string {
  if (minutes % 60 === 0 && minutes >= 60) return `${minutes / 60}h`
  return `${minutes}m`
}

export function SteeringSection({ siteId, readOnly }: { siteId: string; readOnly: boolean }) {
  const queryClient = useQueryClient()
  const steering = useQuery(steeringQuery(siteId))
  const [draft, setDraft] = useState<SettingsDraft | null>(null)

  const saveConfig = useMutation({
    mutationFn: (body: SteeringConfigInput) => putSteering(siteId, body),
    onSuccess: (saved) => {
      setDraft(null)
      toast.success(`Client steering saved (mode: ${saved.mode})`)
      void queryClient.invalidateQueries({ queryKey: keys.siteSteering(siteId) })
      void queryClient.invalidateQueries({ queryKey: keys.siteChanges(siteId) })
    },
    onError: (err) => toast.error(describeError(err).message),
  })

  const applyOne = useMutation({
    mutationFn: (mac: string) => applySteering(siteId, { mac }, false),
    onSuccess: (res, mac) => {
      const first = res.applied[0]
      if (first?.status === 'accepted') {
        toast.success(`Steered ${first.name} to ${first.target_ap}`)
      } else if (first?.error) {
        toast.error(first.error)
      }
      void queryClient.invalidateQueries({ queryKey: keys.siteSteering(siteId) })
      void queryClient.invalidateQueries({ queryKey: keys.siteClients(siteId, 'live') })
      void queryClient.invalidateQueries({ queryKey: keys.siteChanges(siteId) })
      void queryClient.invalidateQueries({ queryKey: keys.client(mac) })
    },
    onError: (err) => toast.error(describeError(err).message),
  })

  const applyBatch = useMutation({
    mutationFn: () => applySteering(siteId, {}, false),
    onSuccess: (res) => {
      const okCount = res.applied.filter((a) => a.status === 'accepted').length
      const errCount = res.applied.filter((a) => a.status === 'error').length
      if (okCount > 0) {
        toast.success(`Steered ${okCount} client${okCount === 1 ? '' : 's'}${res.skipped > 0 ? ` (${res.skipped} deferred)` : ''}`)
      } else if (errCount > 0) {
        toast.error(`${errCount} steer attempt${errCount === 1 ? '' : 's'} failed`)
      } else {
        toast.info('No eligible moves to apply for the current mode')
      }
      void queryClient.invalidateQueries({ queryKey: keys.siteSteering(siteId) })
      void queryClient.invalidateQueries({ queryKey: keys.siteClients(siteId, 'live') })
      void queryClient.invalidateQueries({ queryKey: keys.siteChanges(siteId) })
    },
    onError: (err) => toast.error(describeError(err).message),
  })

  const resetOne = useMutation({
    mutationFn: (mac: string) => resetSteeringBackoff(siteId, mac),
    onSuccess: (_res, mac) => {
      toast.success('Backoff cleared')
      void queryClient.invalidateQueries({ queryKey: keys.siteSteering(siteId) })
      void queryClient.invalidateQueries({ queryKey: keys.siteChanges(siteId) })
      void queryClient.invalidateQueries({ queryKey: keys.client(mac) })
    },
    onError: (err) => toast.error(describeError(err).message),
  })

  const resetAll = useMutation({
    mutationFn: () => resetAllSteeringBackoffs(siteId),
    onSuccess: () => {
      toast.success('All steering backoffs cleared')
      void queryClient.invalidateQueries({ queryKey: keys.siteSteering(siteId) })
      void queryClient.invalidateQueries({ queryKey: keys.siteChanges(siteId) })
    },
    onError: (err) => toast.error(describeError(err).message),
  })

  const exemptClient = useMutation({
    mutationFn: (mac: string) => {
      const existing = steering.data?.affinities.find((a) => a.mac === mac)
      return api.put<unknown>(`/api/clients/${encodeURIComponent(mac)}/meta`, {
        alias: existing?.alias ?? '',
        notes: existing?.notes ?? '',
        preferred_ap: '',
        steering_policy: 'exempt',
      })
    },
    onSuccess: (_res, mac) => {
      toast.success('Client permanently exempted from steering')
      void queryClient.invalidateQueries({ queryKey: keys.siteSteering(siteId) })
      void queryClient.invalidateQueries({ queryKey: keys.client(mac) })
    },
    onError: (err) => toast.error(describeError(err).message),
  })

  const hasApplicable = Boolean(steering.data?.recommendations.some((r) => r.can_apply))

  return (
    <section aria-labelledby="steering-heading" className="grid gap-3">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div className="grid gap-1">
          <div className="flex flex-wrap items-center gap-2">
            <h2 id="steering-heading" className="text-lg font-semibold">
              Client steering
            </h2>
            {steering.data?.in_quiet_hours ? <Chip tone="warn">Quiet hours active</Chip> : null}
          </div>
          <p className="text-sm text-muted-foreground">
            Soft AP affinity and airtime-aware steering using live disconnects. Manual mode only suggests moves; partial auto-applies affinity and signal wins; auto also balances sustained congestion.
          </p>
        </div>
        {steering.data ? (
          <div className="flex items-center gap-2">
            <InfoTip
              label="About steering modes"
              text="Manual: recommendations only (one-click Apply). Partial: auto-applies Affinity and Signal win moves. Auto: also balances sustained airtime congestion. Automated runs are paced by Max moves per run."
            />
            <Segmented
              aria-label="Client steering mode"
              value={steering.data.config.mode as SteeringMode}
              disabled={readOnly || saveConfig.isPending}
              options={[
                { value: 'manual', label: 'Manual' },
                { value: 'partial', label: 'Partial' },
                { value: 'auto', label: 'Auto' },
              ]}
              onValueChange={(mode) => saveConfig.mutate(toConfigInput(steering.data!.config, { mode }))}
            />
          </div>
        ) : null}
      </div>

      {steering.data ? (
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border bg-muted/30 px-3 py-2 text-xs text-muted-foreground">
          <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
            {steering.data.config.mode === 'manual' ? (
              <span>Manual mode · Recommendations are shown below for one-click apply; nothing moves automatically.</span>
            ) : (
              <>
                <span className="font-medium text-foreground">
                  Runs every {steering.data.interval_sec || 60}s · up to {steering.data.config.max_moves_per_run} move{steering.data.config.max_moves_per_run === 1 ? '' : 's'}/run
                </span>
                {steering.data.last_run_at ? (
                  <span>
                    · Last run <RelativeTime value={steering.data.last_run_at} />
                  </span>
                ) : null}
                {steering.data.in_quiet_hours ? (
                  <span className="text-foreground">· Paused (quiet hours)</span>
                ) : steering.data.next_run_at ? (
                  <span>
                    · Next run <RelativeTime value={steering.data.next_run_at} />
                  </span>
                ) : null}
              </>
            )}
          </div>
          {steering.data.config.mode !== 'manual' && hasApplicable && !readOnly ? (
            <Button size="sm" variant="outline" disabled={applyBatch.isPending || applyOne.isPending} onClick={() => applyBatch.mutate()}>
              {applyBatch.isPending ? <Loader2 className="animate-spin" /> : <Play />}
              Apply eligible now
            </Button>
          ) : null}
        </div>
      ) : null}

      {steering.isError ? (
        <ErrorState error={steering.error} title="Could not load client steering" onRetry={() => void steering.refetch()} />
      ) : !steering.data ? (
        <SkeletonRows rows={2} />
      ) : (
        <div className="grid gap-4">
          <RecommendationsPanel
            siteId={siteId}
            items={steering.data.recommendations}
            readOnly={readOnly}
            applyingMac={applyOne.isPending ? applyOne.variables ?? null : null}
            onApply={(mac) => applyOne.mutate(mac)}
          />

          <CooldownPanel
            siteId={siteId}
            items={steering.data.sticky_clients}
            cooldownSteps={steering.data.config.cooldown_steps_min}
            readOnly={readOnly}
            resettingAll={resetAll.isPending}
            resettingMac={resetOne.isPending ? resetOne.variables ?? null : null}
            onReset={(mac) => resetOne.mutate(mac)}
            onResetAll={() => resetAll.mutate()}
          />

          {steering.data.suppressed.length > 0 ? (
            <SuppressedPanel
              siteId={siteId}
              items={steering.data.suppressed}
              readOnly={readOnly}
              exemptingMac={exemptClient.isPending ? exemptClient.variables ?? null : null}
              onExempt={(mac) => exemptClient.mutate(mac)}
            />
          ) : null}

          <AffinitiesPanel siteId={siteId} items={steering.data.affinities} readOnly={readOnly} />

          <SteeringSettingsPanel
            cfg={steering.data.config}
            draft={draft ?? draftFromCfg(steering.data.config)}
            readOnly={readOnly}
            saving={saveConfig.isPending}
            onDraftChange={setDraft}
            onSave={(body) => saveConfig.mutate(body)}
          />
        </div>
      )}
    </section>
  )
}

function RecommendationsPanel({
  siteId,
  items,
  readOnly,
  applyingMac,
  onApply,
}: {
  siteId: string
  items: SteeringRecommendationView[]
  readOnly: boolean
  applyingMac: string | null
  onApply: (mac: string) => void
}) {
  if (items.length === 0) {
    return (
      <div className="rounded-lg border border-dashed px-4 py-5 text-sm text-muted-foreground">
        No steering recommendations right now.
      </div>
    )
  }
  return (
    <div className="grid gap-2">
      {items.map((rec) => {
        const disabled = readOnly || !rec.can_apply || applyingMac !== null
        const isApplying = applyingMac === rec.mac
        return (
          <div key={`${rec.mac}:${rec.category}`} className="flex flex-wrap items-start justify-between gap-3 rounded-lg border bg-card p-3">
            <div className="grid min-w-0 flex-1 gap-1">
              <div className="flex flex-wrap items-center gap-2">
                <Chip tone={categoryTone(rec.category)}>{CATEGORY_LABEL[rec.category] ?? rec.category}</Chip>
                <Link
                  to="/sites/$siteId/clients/$mac"
                  params={{ siteId, mac: rec.mac }}
                  className="font-medium text-brand underline-offset-2 hover:underline"
                >
                  {rec.client_name}
                </Link>
                <span className="font-mono text-xs text-muted-foreground">{rec.ip || rec.mac}</span>
                <span className="text-xs text-muted-foreground">{rec.band} GHz</span>
              </div>
              <div className="flex flex-wrap items-center gap-1.5 text-sm">
                <span className="font-medium">{rec.source_ap_name}</span>
                <span className="text-muted-foreground">
                  ({rec.current_rssi} dBm, {rec.source_util_pct.toFixed(1)}% util)
                </span>
                <ArrowRight className="size-3.5 text-muted-foreground" aria-hidden="true" />
                <span className="font-medium">{rec.target_ap_name}</span>
                <span className="text-muted-foreground">
                  (
                  {rec.target_rssi_est !== null
                    ? `est ${rec.target_rssi_est.toFixed(0)} dBm, n=${rec.target_rssi_samples}`
                    : 'no history'}
                  {rec.rssi_gain_db !== null ? `, ${rec.rssi_gain_db >= 0 ? '+' : ''}${rec.rssi_gain_db.toFixed(1)} dB` : ''},{' '}
                  {rec.target_util_pct.toFixed(1)}% util)
                </span>
              </div>
              <p className="text-xs text-muted-foreground">
                ~{rec.est_airtime_pct.toFixed(2)}% airtime ({rec.mb_per_hr.toFixed(1)} MB/hr) · {rec.why}
              </p>
              {!rec.can_apply && rec.cannot_apply_reason ? (
                <p className="text-xs text-muted-foreground">Apply unavailable: {rec.cannot_apply_reason}</p>
              ) : null}
            </div>
            <Button
              size="sm"
              variant="outline"
              disabled={disabled}
              title={!rec.can_apply ? rec.cannot_apply_reason || 'Remote disconnect unavailable on source AP' : undefined}
              onClick={() => onApply(rec.mac)}
            >
              {isApplying ? <Loader2 className="animate-spin" /> : <Shuffle />}
              Apply
            </Button>
          </div>
        )
      })}
    </div>
  )
}

function CooldownPanel({
  siteId,
  items,
  cooldownSteps,
  readOnly,
  resettingAll,
  resettingMac,
  onReset,
  onResetAll,
}: {
  siteId: string
  items: SteeringBackoffView[]
  cooldownSteps: number[]
  readOnly: boolean
  resettingAll: boolean
  resettingMac: string | null
  onReset: (mac: string) => void
  onResetAll: () => void
}) {
  const scheduleLabel = cooldownSteps.map(formatStepDuration).join(' → ')
  return (
    <Section
      id="steering-cooldown"
      title={`Cooldown & sticky clients (${items.length})`}
      collapsible
      defaultOpen={items.length > 0}
      summary={
        items.length > 0
          ? `${items.length} client${items.length === 1 ? '' : 's'} paused after returning to original AP`
          : 'No clients in cooldown or marked sticky'
      }
    >
      <div className="grid gap-3 text-xs">
        <div className="flex flex-wrap items-start justify-between gap-2">
          <p className="max-w-2xl text-muted-foreground">
            Clients that reconnect to their original AP after a steer pause here with exponential backoff ({scheduleLabel}) to prevent flapping. After exhausting all steps, a client is marked Sticky and skipped until you reset it or it moves on its own.
          </p>
          {items.length > 0 ? (
            <Button size="sm" variant="ghost" disabled={readOnly || resettingAll} onClick={onResetAll}>
              <RotateCcw /> Reset all
            </Button>
          ) : null}
        </div>

        {items.length === 0 ? (
          <div className="rounded-md border border-dashed px-3 py-3 text-muted-foreground">
            No clients are currently in cooldown or marked sticky.
          </div>
        ) : (
          <div className="grid gap-2">
            {items.map((item) => (
              <div key={item.mac} className="flex flex-wrap items-center justify-between gap-2 rounded-md border px-3 py-2">
                <div className="flex flex-wrap items-center gap-2">
                  <Chip tone={item.sticky ? 'crit' : 'warn'}>{item.sticky ? 'Sticky' : 'Cooldown'}</Chip>
                  <Link to="/sites/$siteId/clients/$mac" params={{ siteId, mac: item.mac }} className="font-medium text-brand underline-offset-2 hover:underline">
                    {item.client_name}
                  </Link>
                  {item.client_name !== item.mac ? <span className="font-mono text-muted-foreground">{item.mac}</span> : null}
                  <span className="text-muted-foreground">
                    {item.from_ap} → {item.target_ap}
                    {item.rssi_gain_db !== null ? (
                      <>
                        {' '}
                        · expected{' '}
                        <span className="font-medium text-foreground">
                          {item.rssi_gain_db >= 0 ? '+' : ''}
                          {item.rssi_gain_db.toFixed(1)} dB
                        </span>
                        {item.current_rssi !== null && item.target_rssi_est !== null
                          ? ` (${item.current_rssi} → ${item.target_rssi_est.toFixed(0)} dBm)`
                          : ''}
                      </>
                    ) : null}{' '}
                    · attempts: {item.attempts}
                    {item.sticky ? (
                      ' · paused until reset'
                    ) : item.cooldown_until ? (
                      <>
                        {' '}
                        · retries <RelativeTime value={item.cooldown_until} />
                      </>
                    ) : null}
                  </span>
                </div>
                <Button size="sm" variant="outline" disabled={readOnly || resettingMac === item.mac} onClick={() => onReset(item.mac)}>
                  Reset
                </Button>
              </div>
            ))}
          </div>
        )}
      </div>
    </Section>
  )
}

function SuppressedPanel({
  siteId,
  items,
  readOnly,
  exemptingMac,
  onExempt,
}: {
  siteId: string
  items: SteeringSuppressedView[]
  readOnly: boolean
  exemptingMac: string | null
  onExempt: (mac: string) => void
}) {
  return (
    <Section
      id="steering-suppressed"
      title={`Suppressed by guardrails (${items.length})`}
      collapsible
      defaultOpen={false}
      summary="Clients currently skipped due to mobile detection, dwell, cooldown, failover, policy, or signal history."
    >
      <div className="grid gap-2 text-xs">
        {items.map((item) => (
          <div key={`${item.mac}:${item.reason}`} className="flex flex-wrap items-center justify-between gap-2 rounded-md border px-3 py-2">
            <div className="flex flex-wrap items-center gap-2">
              <Chip tone="idle">{SUPPRESSED_LABEL[item.reason] ?? item.reason}</Chip>
              <Link to="/sites/$siteId/clients/$mac" params={{ siteId, mac: item.mac }} className="font-medium text-brand underline-offset-2 hover:underline">
                {item.client_name}
              </Link>
              <span className="text-muted-foreground">
                {item.ap_name} · {item.band} GHz
              </span>
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <span className="text-muted-foreground">{item.detail}</span>
              {item.reason === 'mobile_client' && !readOnly ? (
                <Button
                  size="sm"
                  variant="outline"
                  disabled={exemptingMac !== null}
                  onClick={() => onExempt(item.mac)}
                >
                  {exemptingMac === item.mac ? <Loader2 className="animate-spin" /> : null}
                  Exempt
                </Button>
              ) : null}
            </div>
          </div>
        ))}
      </div>
    </Section>
  )
}

function AffinitiesPanel({ siteId, items, readOnly }: { siteId: string; items: SteeringAffinityView[]; readOnly: boolean }) {
  const queryClient = useQueryClient()
  const siteAPs = useQuery(siteAPsQuery(siteId))
  const siteClients = useQuery(siteClientsQuery(siteId))

  const [selectedMAC, setSelectedMAC] = useState('')
  const [selectedAP, setSelectedAP] = useState('')
  const [selectedPolicy, setSelectedPolicy] = useState<'prefer' | 'prefer_if_stronger' | 'exempt'>('prefer')

  const saveMeta = useMutation({
    mutationFn: ({ mac, alias, notes, preferred_ap, steering_policy }: { mac: string; alias: string; notes: string; preferred_ap: string; steering_policy: string }) =>
      api.put<unknown>(`/api/clients/${encodeURIComponent(mac)}/meta`, {
        alias,
        notes,
        preferred_ap,
        steering_policy,
      }),
    onSuccess: (_res, vars) => {
      toast.success(vars.steering_policy ? 'Client affinity saved' : 'Client affinity cleared')
      setSelectedMAC('')
      setSelectedAP('')
      setSelectedPolicy('prefer')
      void queryClient.invalidateQueries({ queryKey: keys.siteSteering(siteId) })
      void queryClient.invalidateQueries({ queryKey: keys.client(vars.mac) })
    },
    onError: (err) => toast.error(describeError(err).message),
  })

  const sortedClients = [...(siteClients.data ?? [])].toSorted((a, b) => a.name.toLowerCase().localeCompare(b.name.toLowerCase()))
  const canSave = !readOnly && !saveMeta.isPending && selectedMAC !== '' && (selectedPolicy === 'exempt' || selectedAP !== '')

  const handleSave = () => {
    const existing = items.find((i) => i.mac === selectedMAC)
    saveMeta.mutate({
      mac: selectedMAC,
      alias: existing?.alias ?? '',
      notes: existing?.notes ?? '',
      preferred_ap: selectedPolicy === 'exempt' ? '' : selectedAP,
      steering_policy: selectedPolicy,
    })
  }

  return (
    <Section
      id="steering-affinities"
      title={`Client affinities (${items.length})`}
      collapsible
      defaultOpen={false}
      summary={
        items.length > 0
          ? `${items.length} client${items.length === 1 ? '' : 's'} with a preferred AP or exemption`
          : 'Pin clients to a preferred AP or exempt them from steering'
      }
    >
      <div className="grid gap-4 text-xs">
        <p className="text-muted-foreground">
          Pin stationary devices (like cameras or smart plugs) to their best AP with soft affinity, or exempt sensitive clients from steering altogether. If a preferred AP goes offline, pinned clients automatically fail over and stay connected elsewhere. You can also edit this from any client&apos;s detail page.
        </p>

        {items.length > 0 ? (
          <div className="grid gap-2">
            {items.map((item) => (
              <div key={item.mac} className="flex flex-wrap items-center justify-between gap-2 rounded-md border px-3 py-2">
                <div className="flex flex-wrap items-center gap-2">
                  <Chip tone={item.steering_policy === 'exempt' ? 'idle' : 'info'}>
                    {POLICY_LABEL[item.steering_policy || 'prefer'] ?? item.steering_policy}
                  </Chip>
                  <Link to="/sites/$siteId/clients/$mac" params={{ siteId, mac: item.mac }} className="font-medium text-brand underline-offset-2 hover:underline">
                    {item.client_name}
                  </Link>
                  {item.client_name !== item.mac ? <span className="font-mono text-muted-foreground">{item.mac}</span> : null}
                  {item.steering_policy !== 'exempt' && item.preferred_ap_name ? (
                    <span className="text-muted-foreground">→ {item.preferred_ap_name}</span>
                  ) : null}
                  <span className="text-muted-foreground">
                    · {item.connected ? `on ${item.current_ap_name || item.current_ap_id}` : 'offline'}
                  </span>
                </div>
                <Button
                  size="sm"
                  variant="ghost"
                  disabled={readOnly || saveMeta.isPending}
                  onClick={() =>
                    saveMeta.mutate({
                      mac: item.mac,
                      alias: item.alias ?? '',
                      notes: item.notes ?? '',
                      preferred_ap: '',
                      steering_policy: '',
                    })
                  }
                >
                  <X /> Clear
                </Button>
              </div>
            ))}
          </div>
        ) : (
          <div className="rounded-md border border-dashed px-3 py-3 text-muted-foreground">
            No client affinities or exemptions configured yet.
          </div>
        )}

        <div className="grid gap-2 rounded-md border bg-muted/20 p-3">
          <span className="font-medium text-foreground">Pin a client or set exemption</span>
          <div className="grid gap-2 sm:grid-cols-2 lg:grid-cols-[minmax(0,1.4fr)_minmax(0,1fr)_minmax(0,1fr)_auto]">
            <div className="grid gap-1">
              <label htmlFor="affinity-client" className="text-muted-foreground">
                Client
              </label>
              <ClientCombobox
                id="affinity-client"
                clients={sortedClients}
                value={selectedMAC}
                disabled={readOnly}
                onChange={setSelectedMAC}
              />
            </div>
            <div className="grid gap-1">
              <label htmlFor="affinity-policy" className="text-muted-foreground">
                Policy
              </label>
              <select
                id="affinity-policy"
                value={selectedPolicy}
                disabled={readOnly}
                onChange={(e) => setSelectedPolicy(e.target.value as 'prefer' | 'prefer_if_stronger' | 'exempt')}
                className={inputClass}
              >
                <option value="prefer">Prefer AP</option>
                <option value="prefer_if_stronger">Prefer if stronger</option>
                <option value="exempt">Exempt (never steer)</option>
              </select>
            </div>
            <div className="grid gap-1">
              <label htmlFor="affinity-ap" className="text-muted-foreground">
                Preferred AP
              </label>
              <select
                id="affinity-ap"
                value={selectedPolicy === 'exempt' ? '' : selectedAP}
                disabled={readOnly || selectedPolicy === 'exempt'}
                onChange={(e) => setSelectedAP(e.target.value)}
                className={inputClass}
              >
                <option value="">{selectedPolicy === 'exempt' ? 'Not used' : 'Select an AP…'}</option>
                {(siteAPs.data ?? []).map((ap) => (
                  <option key={ap.id} value={ap.id}>
                    {ap.name || ap.id}
                  </option>
                ))}
              </select>
            </div>
            <div className="flex items-end">
              <Button size="sm" disabled={!canSave} onClick={handleSave} className="h-11 w-full fine:md:h-9 lg:w-auto">
                {saveMeta.isPending ? <Loader2 className="animate-spin" /> : null}
                Save affinity
              </Button>
            </div>
          </div>
        </div>
      </div>
    </Section>
  )
}

function ClientCombobox({
  id,
  clients,
  value,
  disabled,
  onChange,
}: {
  id: string
  clients: Array<{ mac: string; name: string; ip: string; ap_id: string; ap_name: string; band: string; rssi: number }>
  value: string
  disabled: boolean
  onChange: (mac: string) => void
}) {
  const [open, setOpen] = useState(false)
  const selected = clients.find((c) => c.mac === value)

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <button
          type="button"
          id={id}
          role="combobox"
          aria-expanded={open}
          aria-controls={`${id}-listbox`}
          disabled={disabled}
          className={cn(inputClass, 'cursor-pointer items-center justify-between gap-2 text-left')}
        >
          <span className={cn('truncate', !selected && 'text-muted-foreground')}>
            {selected ? `${selected.name}${selected.ip ? ` (${selected.ip})` : ''}` : 'Search and select a client…'}
          </span>
          <ChevronsUpDown aria-hidden="true" className="size-4 shrink-0 text-muted-foreground" />
        </button>
      </PopoverTrigger>
      <PopoverContent className="w-[var(--radix-popover-trigger-width)] min-w-72 p-0">
        <Command
          filter={(itemValue, search, keywords) => {
            const hay = `${itemValue} ${(keywords ?? []).join(' ')}`.toLowerCase()
            return hay.includes(search.toLowerCase()) ? 1 : 0
          }}
        >
          <CommandInput placeholder="Filter by name, IP, MAC, or AP…" autoCapitalize="none" autoCorrect="off" spellCheck={false} />
          <CommandList id={`${id}-listbox`}>
            <CommandEmpty>No matching clients.</CommandEmpty>
            {clients.map((c) => (
              <CommandItem
                key={c.mac}
                value={c.mac}
                keywords={[c.name, c.ip, c.mac, c.ap_name || c.ap_id]}
                onSelect={() => {
                  onChange(c.mac)
                  setOpen(false)
                }}
              >
                <Check aria-hidden="true" className={cn('size-4 shrink-0 text-brand', c.mac !== value && 'invisible')} />
                <span className="grid min-w-0 flex-1">
                  <span className="truncate font-medium">{c.name}</span>
                  <span className="truncate text-xs text-muted-foreground">
                    {c.ip || c.mac} · {c.ap_name || c.ap_id} · {c.band} GHz · {c.rssi} dBm
                  </span>
                </span>
              </CommandItem>
            ))}
          </CommandList>
        </Command>
      </PopoverContent>
    </Popover>
  )
}

function SteeringSettingsPanel({
  cfg,
  draft,
  readOnly,
  saving,
  onDraftChange,
  onSave,
}: {
  cfg: SteeringConfigView
  draft: SettingsDraft
  readOnly: boolean
  saving: boolean
  onDraftChange: (next: SettingsDraft) => void
  onSave: (body: SteeringConfigInput) => void
}) {
  const {
    bands,
    maxMoves,
    clientDwell,
    congestedUtil,
    sustainedMin,
    minGain,
    signalWinMaxRssi,
    rssiFloor,
    cooldownSteps,
    skipMobile,
    softFenceEnabled,
    softFenceSec,
    qhEnabled,
    qhStart,
    qhEnd,
  } = draft
  const update = (patch: Partial<SettingsDraft>) => onDraftChange({ ...draft, ...patch })

  const toggleBand = (band: string) => {
    const next = bands.includes(band) ? (bands.length > 1 ? bands.filter((b) => b !== band) : bands) : [...bands, band].toSorted()
    update({ bands: next })
  }

  const parsedMaxMoves = parseBoundedNumber(maxMoves, 1, 20, true)
  const parsedClientDwell = parseBoundedNumber(clientDwell, 0, 86400, true)
  const parsedCongestedUtil = parseBoundedNumber(congestedUtil, 1, 100)
  const parsedSustainedMin = parseBoundedNumber(sustainedMin, 0, 120, true)
  const parsedMinGain = parseBoundedNumber(minGain, 1, 40, true)
  const parsedSignalWinMaxRssi = parseBoundedNumber(signalWinMaxRssi, -95, -30, true)
  const parsedRssiFloor = parseBoundedNumber(rssiFloor, -95, -30, true)
  const parsedCooldownSteps = parseCooldownSteps(cooldownSteps)
  const parsedSoftFenceSec = parseBoundedNumber(softFenceSec, 15, 120, true)

  const validationError =
    parsedMaxMoves === null
      ? 'Max moves per run must be a whole number between 1 and 20.'
      : parsedClientDwell === null
        ? 'Client min dwell (s) must be a whole number between 0 and 86400.'
        : parsedCongestedUtil === null
          ? 'Congested util (%) must be between 1 and 100.'
          : parsedSustainedMin === null
            ? 'Sustained window (min) must be a whole number between 0 and 120.'
            : parsedMinGain === null
              ? 'Min RSSI gain (dB) must be a whole number between 1 and 40.'
              : parsedSignalWinMaxRssi === null
                ? 'Signal win max RSSI (dBm) must be a whole number between -95 and -30.'
                : parsedRssiFloor === null
                  ? 'Target RSSI floor (dBm) must be a whole number between -95 and -30.'
                  : parsedCooldownSteps === null
                    ? 'Cooldown steps (min) must be 1–10 comma-separated whole numbers between 1 and 10080.'
                    : parsedSoftFenceSec === null
                      ? 'Fence duration (s) must be a whole number between 15 and 120.'
                      : qhEnabled && (!HHMM_RE.test(qhStart.trim()) || !HHMM_RE.test(qhEnd.trim()) || qhStart.trim() === qhEnd.trim())
                        ? 'Quiet hours require distinct HH:MM start and end times.'
                        : null

  return (
    <Section
      id="steering-settings"
      title="Settings & quiet hours"
      collapsible
      defaultOpen={false}
      summary={`${cfg.bands.map((b) => `${b} GHz`).join(', ')} · max ${cfg.max_moves_per_run}/run · dwell ${cfg.client_min_dwell_sec}s${cfg.skip_mobile_clients ? ' · skip mobile' : ''}${cfg.soft_fence_enabled ? ` · soft fence ${cfg.soft_fence_sec}s` : ''} · ${cfg.quiet_hours?.enabled ? `quiet ${cfg.quiet_hours.start}–${cfg.quiet_hours.end}` : 'no quiet hours'}`}
    >
      <div className="grid gap-4 text-sm">
        <div className="flex flex-wrap items-center gap-3">
          <div className="flex items-center gap-1.5">
            <span className="font-medium">Bands</span>
            <InfoTip
              label="About Bands"
              text="Which Wi-Fi bands steering evaluates. 2.4 GHz covers most IoT devices; add 5 GHz to also steer dual-band clients."
            />
          </div>
          {(['2.4', '5'] as const).map((band) => (
            <label key={band} className="inline-flex items-center gap-1.5">
              <input
                type="checkbox"
                checked={bands.includes(band)}
                disabled={readOnly}
                onChange={() => toggleBand(band)}
              />
              {band} GHz
            </label>
          ))}
        </div>

        <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
          <div className="grid gap-1">
            <FieldLabel
              htmlFor="steering-max-moves"
              label="Max moves per run"
              tip="Maximum clients disconnected during each 60-second automatic evaluation tick, so too many devices are not dropped at once."
            />
            <Input
              id="steering-max-moves"
              type="number"
              min={1}
              max={20}
              value={maxMoves}
              disabled={readOnly}
              aria-invalid={parsedMaxMoves === null}
              onChange={(e) => update({ maxMoves: e.target.value })}
            />
          </div>
          <div className="grid gap-1">
            <FieldLabel
              htmlFor="steering-client-dwell"
              label="Client min dwell (s)"
              tip="Minimum time a client must stay connected before steering considers moving it. Prevents interrupting newly connected or roaming devices."
            />
            <Input
              id="steering-client-dwell"
              type="number"
              min={0}
              max={86400}
              value={clientDwell}
              disabled={readOnly}
              aria-invalid={parsedClientDwell === null}
              onChange={(e) => update({ clientDwell: e.target.value })}
            />
          </div>
          <div className="grid gap-1">
            <FieldLabel
              htmlFor="steering-congested-util"
              label="Congested util (%)"
              tip="Total channel utilization threshold (own traffic, neighbors, and interference) before Auto mode considers airtime balancing."
            />
            <Input
              id="steering-congested-util"
              type="number"
              min={1}
              max={100}
              value={congestedUtil}
              disabled={readOnly}
              aria-invalid={parsedCongestedUtil === null}
              onChange={(e) => update({ congestedUtil: e.target.value })}
            />
          </div>
          <div className="grid gap-1">
            <FieldLabel
              htmlFor="steering-sustained-min"
              label="Sustained window (min)"
              tip="How long a radio must stay continuously above the congestion threshold before airtime balancing triggers, ignoring brief spikes."
            />
            <Input
              id="steering-sustained-min"
              type="number"
              min={0}
              max={120}
              value={sustainedMin}
              disabled={readOnly}
              aria-invalid={parsedSustainedMin === null}
              onChange={(e) => update({ sustainedMin: e.target.value })}
            />
          </div>
          <div className="grid gap-1">
            <FieldLabel
              htmlFor="steering-min-gain"
              label="Min RSSI gain (dB)"
              tip="Minimum historical signal improvement required on another AP before recommending a Signal win move."
            />
            <Input
              id="steering-min-gain"
              type="number"
              min={1}
              max={40}
              value={minGain}
              disabled={readOnly}
              aria-invalid={parsedMinGain === null}
              onChange={(e) => update({ minGain: e.target.value })}
            />
          </div>
          <div className="grid gap-1">
            <FieldLabel
              htmlFor="steering-signal-win-max-rssi"
              label="Signal win max RSSI (dBm)"
              tip="Only trigger Signal win moves when a client's current signal is at or worse than this threshold (default -67 dBm). Does not limit Preferred AP affinity or Airtime balance congestion moves."
            />
            <Input
              id="steering-signal-win-max-rssi"
              type="number"
              min={-95}
              max={-30}
              value={signalWinMaxRssi}
              disabled={readOnly}
              aria-invalid={parsedSignalWinMaxRssi === null}
              onChange={(e) => update({ signalWinMaxRssi: e.target.value })}
            />
          </div>
          <div className="grid gap-1">
            <FieldLabel
              htmlFor="steering-rssi-floor"
              label="Target RSSI floor (dBm)"
              tip="Weakest acceptable historical signal on a peer AP when offloading talkers during airtime balancing."
            />
            <Input
              id="steering-rssi-floor"
              type="number"
              min={-95}
              max={-30}
              value={rssiFloor}
              disabled={readOnly}
              aria-invalid={parsedRssiFloor === null}
              onChange={(e) => update({ rssiFloor: e.target.value })}
            />
          </div>
          <div className="grid gap-1">
            <FieldLabel
              htmlFor="steering-cooldown-steps"
              label="Cooldown steps (min)"
              tip="Comma-separated backoff delays in minutes after a failed steer returns to the original AP (1–10 entries, each 1–10080). Failed-steer retries bypass Client min dwell."
            />
            <Input
              id="steering-cooldown-steps"
              type="text"
              inputMode="numeric"
              placeholder="2, 30, 120, 360"
              value={cooldownSteps}
              disabled={readOnly}
              aria-invalid={parsedCooldownSteps === null}
              onChange={(e) => update({ cooldownSteps: e.target.value })}
            />
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-2 rounded-md border p-3">
          <label className="inline-flex items-center gap-2 font-medium">
            <input type="checkbox" checked={skipMobile} disabled={readOnly} onChange={(e) => update({ skipMobile: e.target.checked })} />
            Skip mobile clients (phones, tablets, laptops)
          </label>
          <InfoTip
            label="About skip mobile clients"
            text="Automatically skips devices that show repeated same-AP RSSI oscillations (>=20 dB spread with >=3 jumps of >=12 dB both up and down across 5+ sessions) or use a randomized (private) MAC (ac/ax/be on either band or 5 GHz). Explicit Preferred AP affinities still override this."
          />
        </div>

        <div className="grid gap-2 rounded-md border p-3">
          <div className="flex flex-wrap items-center gap-2">
            <label className="inline-flex items-center gap-2 font-medium">
              <input type="checkbox" checked={softFenceEnabled} disabled={readOnly} onChange={(e) => update({ softFenceEnabled: e.target.checked })} />
              Soft-fence sticky clients
            </label>
            <InfoTip
              label="About soft-fence sticky clients"
              text="When a client returns to its original AP and retries, temporarily blocks its MAC on only that AP via BannedUpdate (without reconnecting the AP) so it must join the target AP. Automatically clears on landing or after the timeout so failover stays intact."
            />
          </div>
          {softFenceEnabled ? (
            <div className="grid max-w-44 gap-1">
              <FieldLabel
                htmlFor="steering-soft-fence-sec"
                label="Fence duration (s)"
                tip="Maximum seconds a sticky client stays temporarily blocked on the source AP before the fail-safe automatically removes it (15–120 s)."
              />
              <Input
                id="steering-soft-fence-sec"
                type="number"
                min={15}
                max={120}
                value={softFenceSec}
                disabled={readOnly}
                aria-invalid={parsedSoftFenceSec === null}
                onChange={(e) => update({ softFenceSec: e.target.value })}
              />
            </div>
          ) : null}
        </div>

        <div className="grid gap-2 rounded-md border p-3">
          <div className="flex items-center gap-2">
            <label className="inline-flex items-center gap-2 font-medium">
              <input type="checkbox" checked={qhEnabled} disabled={readOnly} onChange={(e) => update({ qhEnabled: e.target.checked })} />
              Pause automated steers during quiet hours
            </label>
            <InfoTip
              label="About quiet hours"
              text="Local-time window (using the site timezone) during which automated background moves pause. Overnight spans like 22:00 to 07:00 are supported. Manual Apply still works."
            />
          </div>
          {qhEnabled ? (
            <div className="flex flex-wrap items-center gap-3">
              <div className="grid gap-1">
                <label htmlFor="steering-qh-start" className="text-xs text-muted-foreground">
                  Start (HH:MM)
                </label>
                <Input id="steering-qh-start" type="time" value={qhStart} disabled={readOnly} onChange={(e) => update({ qhStart: e.target.value })} className="w-32" />
              </div>
              <div className="grid gap-1">
                <label htmlFor="steering-qh-end" className="text-xs text-muted-foreground">
                  End (HH:MM)
                </label>
                <Input id="steering-qh-end" type="time" value={qhEnd} disabled={readOnly} onChange={(e) => update({ qhEnd: e.target.value })} className="w-32" />
              </div>
            </div>
          ) : null}
        </div>

        {validationError ? (
          <p role="alert" className="text-xs text-destructive">
            {validationError}
          </p>
        ) : null}

        <div className="flex justify-end">
          <Button
            disabled={readOnly || saving || validationError !== null}
            onClick={() => {
              if (
                validationError !== null ||
                parsedMaxMoves === null ||
                parsedClientDwell === null ||
                parsedCongestedUtil === null ||
                parsedSustainedMin === null ||
                parsedMinGain === null ||
                parsedSignalWinMaxRssi === null ||
                parsedRssiFloor === null ||
                parsedCooldownSteps === null ||
                parsedSoftFenceSec === null
              ) {
                return
              }
              onSave(
                toConfigInput(cfg, {
                  bands,
                  max_moves_per_run: parsedMaxMoves,
                  client_min_dwell_sec: parsedClientDwell,
                  congested_util_pct: parsedCongestedUtil,
                  sustained_congestion_min: parsedSustainedMin,
                  min_rssi_gain_db: parsedMinGain,
                  signal_win_rssi_threshold_dbm: parsedSignalWinMaxRssi,
                  target_rssi_floor_dbm: parsedRssiFloor,
                  cooldown_steps_min: parsedCooldownSteps,
                  skip_mobile_clients: skipMobile,
                  soft_fence_enabled: softFenceEnabled,
                  soft_fence_sec: parsedSoftFenceSec,
                  quiet_hours: { enabled: qhEnabled, start: qhStart.trim(), end: qhEnd.trim() },
                }),
              )
            }}
          >
            {saving ? <Loader2 className="animate-spin" /> : null}
            Save steering settings
          </Button>
        </div>
      </div>
    </Section>
  )
}
