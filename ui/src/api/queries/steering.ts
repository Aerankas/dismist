import { queryOptions } from '@tanstack/react-query'
import { api } from '@/api/client'
import { keys, stale } from '@/api/keys'
import type {
  QuietHoursView,
  SteeringAffinityView,
  SteeringApplyInput,
  SteeringApplyItemView,
  SteeringApplyResult,
  SteeringBackoffView,
  SteeringConfigInput,
  SteeringConfigView,
  SteeringRecommendationView,
  SteeringSuppressedView,
  SteeringView,
} from '@/gen/api.gen'

export type {
  QuietHoursView,
  SteeringAffinityView,
  SteeringApplyInput,
  SteeringApplyItemView,
  SteeringApplyResult,
  SteeringBackoffView,
  SteeringConfigInput,
  SteeringConfigView,
  SteeringRecommendationView,
  SteeringSuppressedView,
  SteeringView,
}

const steeringPath = (siteId: string) => `/api/sites/${encodeURIComponent(siteId)}/steering`

export function steeringQuery(siteId: string) {
  return queryOptions({
    queryKey: keys.siteSteering(siteId),
    queryFn: ({ signal }) => api.get<SteeringView>(steeringPath(siteId), { signal }),
    staleTime: stale.live,
    refetchInterval: 15_000,
  })
}

export function putSteering(siteId: string, body: SteeringConfigInput) {
  return api.put<SteeringConfigView>(steeringPath(siteId), body)
}

export function applySteering(siteId: string, body: SteeringApplyInput = {}, dryRun = false) {
  return api.post<SteeringApplyResult>(`${steeringPath(siteId)}/apply`, body, {
    query: dryRun ? { dry_run: 1 } : undefined,
  })
}

export function resetSteeringBackoff(siteId: string, mac: string) {
  return api.delete<{ mac: string; status: string }>(`${steeringPath(siteId)}/backoff/${encodeURIComponent(mac)}`)
}

export function resetAllSteeringBackoffs(siteId: string) {
  return api.post<{ site_id: string; status: string }>(`${steeringPath(siteId)}/backoff/reset`, {})
}
