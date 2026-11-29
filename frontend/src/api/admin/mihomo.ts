import { apiClient } from '@/api/client'

export type MihomoTab = 'subscriptions' | 'dynamic' | 'nodes' | 'kernel'

export interface ProxySubscription {
  id: string
  name: string
  label: string
  display_url: string
  disabled: boolean
  node_count: number
}

export interface MihomoNode {
  name: string
  display_name: string
  state: string
  dynamic: boolean
  subscription_ids: string[]
}

export interface MihomoStatus {
  installed: boolean
  running: boolean
  busy: boolean
  phase: string
  endpoint: string
  nodes: number
  node_states: MihomoNode[]
  subscription_items: ProxySubscription[]
  dynamic_items: { id: string; name: string }[]
  selected: string
  rules: string[]
  error?: string
}

export interface MihomoCommand {
  action: string
  name?: string
  subscriptions?: string[]
  dynamic_proxies?: string[]
  rules?: string[]
}

export interface NodeTestResult {
  success: boolean
  latency_ms?: number
  message?: string
}

const apiPath = '/admin/system/mihomo'

export async function getMihomoStatus(signal?: AbortSignal): Promise<MihomoStatus> {
  return (await apiClient.get<MihomoStatus>(apiPath, { signal })).data
}

export async function manageMihomo(command: MihomoCommand): Promise<MihomoStatus> {
  return (await apiClient.post<MihomoStatus>(apiPath, command, { timeout: 90_000 })).data
}

export async function testMihomoNode(name: string): Promise<NodeTestResult> {
  return (await apiClient.post<NodeTestResult>(apiPath + '/nodes/' + encodeURIComponent(name) + '/test', {}, { timeout: 30_000 })).data
}
